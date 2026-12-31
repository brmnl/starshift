//go:build integration

package switchtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// envCost starts the measurement of TestUpstreamFileCost. Its value is
	// the list of the rates to measure, in requests per second and
	// separated by commas, or "search": the test then raises the rate step
	// by step and reports which steps the arrangement held.
	envCost = "STARSHIFT_SWITCHTEST_COST"
	// envCostRuns sets the number of runs on each route, for each kind of
	// load and each rate. It is even, and the default is costRuns.
	envCostRuns = "STARSHIFT_SWITCHTEST_COST_RUNS"
	// envCostTime sets the measured time of a run. The default is costTime.
	envCostTime = "STARSHIFT_SWITCHTEST_COST_TIME"

	// costRuns is the default number of counted runs on each route, and
	// costTime the default measured time of a run.
	costRuns = 6
	costTime = 30 * time.Second
	// costWarmUp is the time of load at the start of a run whose latencies
	// are not measured: the connections are opened in it.
	costWarmUp = 3 * time.Second
	// costTimeout is the time after which a request without a complete
	// response has failed.
	costTimeout = 10 * time.Second
	// costAttempts bounds the pairs of runs for each kind of load and each
	// rate: a pair that is not counted is measured again, until this many
	// times the wanted number of pairs were measured.
	costAttempts = 3
	// searchTime is the measured time of one step of the search.
	searchTime = 10 * time.Second
	// perSender is the rate of one sender, in requests per second. A run
	// has one sender for each perSender requests per second of its rate,
	// and not fewer than leastSenders or more than mostSenders. A sender
	// has one request in progress at a time, so the load of the kind
	// http1Kept uses one connection for each sender.
	perSender    = 50
	leastSenders = 4
	mostSenders  = 128
	// costRelease is the upstream alias of the one application.
	costRelease = "cost"
	// refusing is an address at which nothing listens in the ingress
	// container. No name is resolved for it.
	refusing = "127.0.0.1"
	// readBatches and readBatch are the number of batches, and of reads in
	// a batch, with which the test process times the read of an upstream
	// file.
	readBatches = 20
	readBatch   = 1000
	// pacedReads and pacedInterval are the number of single reads that the
	// test process times, and the pause before each of them.
	pacedReads    = 300
	pacedInterval = 10 * time.Millisecond
	// idleReadings is the number of short intervals without a request over
	// which the processor time of the ingress container is read.
	idleReadings = 5
)

// costPlan holds the parameters of the measurement.
type costPlan struct {
	search bool
	rates  []int
	runs   int
	time   time.Duration
}

// readCostPlan reads the parameters of the measurement from the
// environment.
func readCostPlan(t *testing.T) costPlan {
	t.Helper()
	p := costPlan{runs: costRuns, time: costTime}
	switch value := os.Getenv(envCost); value {
	case "":
		t.Skipf("the measurement runs on request: set %s to rates in requests per second, or to \"search\"", envCost)
	case "search":
		p.search = true
	default:
		for text := range strings.SplitSeq(value, ",") {
			rate, err := strconv.Atoi(strings.TrimSpace(text))
			if err != nil || rate < 1 {
				t.Fatalf("%s: got %q, want rates in requests per second, separated by commas, or \"search\"", envCost, value)
			}
			p.rates = append(p.rates, rate)
		}
	}
	if value := os.Getenv(envCostRuns); value != "" {
		runs, err := strconv.Atoi(value)
		if err != nil || runs < 2 || runs%2 != 0 {
			t.Fatalf("%s: got %q, want an even number of 2 or more", envCostRuns, value)
		}
		p.runs = runs
	}
	if value := os.Getenv(envCostTime); value != "" {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			t.Fatalf("%s: got %q, want a duration above zero", envCostTime, value)
		}
		p.time = d
	}
	return p
}

// searchRates returns the steps of the search, in requests per second.
func searchRates() []int {
	return []int{250, 500, 1000, 1500, 2000, 2500, 3000, 4000, 5000, 6000, 8000, 10000, 12000, 16000}
}

// duration estimates how long the test takes when it runs every kind of
// load and every rate.
func (p costPlan) duration() time.Duration {
	const kinds, between = 2, 5 * time.Second
	if p.search {
		return time.Minute + time.Duration(kinds*len(searchRates()))*(costWarmUp+searchTime+between)
	}
	run := costWarmUp + p.time + between
	return time.Minute + run + time.Duration(kinds*len(p.rates)*p.runs*costAttempts*2)*run
}

// costBench is the arrangement of the measurement: the ingress, one
// application, and two routes to it that differ only in how the upstream is
// named. One route has the address written in its configuration. The other
// reads it from a file for each request, as the mechanism byFile does.
type costBench struct {
	server *server
	// arranged is true when the ingress serves the two routes, and swapped
	// tells which host name each route has: the written address is on
	// hostA and the file on hostB, or, when swapped, the other way round.
	// Half of the runs are measured in each arrangement, so that a
	// difference between the two host names cancels out.
	arranged bool
	swapped  bool
}

// newCostBench starts the server and the application and adds the two
// routes. Everything is stopped and removed when the test ends.
func newCostBench(ctx context.Context, t *testing.T) *costBench {
	t.Helper()
	s := startServer(ctx, t, false, byReload)
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		if t.Failed() {
			t.Logf("log of the application:\n%s", logTail(ctx, s.name+"-"+costRelease))
		}
		if err := s.stopApp(ctx, costRelease); err != nil {
			t.Errorf("stop the application: %v", err)
		}
	})
	if err := s.startApp(ctx, costRelease, 0); err != nil {
		t.Fatalf("start the application: %v", err)
	}
	for deadline := time.Now().Add(readinessTimeout); ; {
		err := s.probe(ctx, upstreamOf(costRelease))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readiness of the application: %v", err)
		}
		if !sleep(ctx, 100*time.Millisecond) {
			t.Fatalf("interrupted while the application started: %v", context.Cause(ctx))
		}
	}
	b := &costBench{server: s}
	// Each site has its file, whichever of the two reads it.
	for _, entry := range b.sites(false) {
		if err := s.point(entry); err != nil {
			t.Fatalf("upstream file of %s: %v", entry.name, err)
		}
	}
	b.arrange(ctx, t, false)
	return b
}

// sites returns the two sites of an arrangement.
func (b *costBench) sites(swapped bool) []site {
	return []site{
		{name: "a", host: hostA, upstream: upstreamOf(costRelease), fromFile: swapped},
		{name: "b", host: hostB, upstream: upstreamOf(costRelease), fromFile: !swapped},
	}
}

// target returns the host name, as the target of a client, of the route
// with the file or of the route with the written address.
func (b *costBench) target(fromFile bool) target {
	if fromFile != b.swapped {
		return targetB
	}
	return targetA
}

// arrange makes the ingress serve the two routes in the given arrangement,
// by a reload, and checks them. It does nothing when the ingress serves
// that arrangement already.
func (b *costBench) arrange(ctx context.Context, t *testing.T, swapped bool) {
	t.Helper()
	if b.arranged && b.swapped == swapped {
		return
	}
	if _, err := b.server.activate(ctx, b.sites(swapped)); err != nil {
		t.Fatalf("sites of the measurement: %v", err)
	}
	b.arranged, b.swapped = true, swapped
	if err := b.control(ctx); err != nil {
		t.Fatalf("control of the two routes: %v", err)
	}
}

// control checks that the two routes differ as the measurement assumes.
// While the file names an address at which nothing listens, the route with
// the file answers 502 and the other route answers 200. With the alias of
// the application in the file again, both answer 200. Nothing is reloaded
// in between, so the route with the file reads the file for each request
// and the other route does not read it.
func (b *costBench) control(ctx context.Context) error {
	s := b.server
	d := newDialer(netip.AddrPortFrom(s.address, 443).String(), 0)
	defer d.close()
	var pointer site
	for _, entry := range b.sites(b.swapped) {
		if entry.fromFile {
			pointer = entry
		}
	}
	steps := []struct {
		alias string
		want  int
	}{
		{alias: refusing, want: http.StatusBadGateway},
		{alias: costRelease, want: http.StatusOK},
	}
	for _, step := range steps {
		pointer.upstream = upstreamOf(step.alias)
		if err := s.point(pointer); err != nil {
			return fmt.Errorf("upstream file of %s: %w", pointer.name, err)
		}
		for _, fromFile := range []bool{true, false} {
			want := http.StatusOK
			if fromFile {
				want = step.want
			}
			c := newClient(row{b.target(fromFile), http1New}, d, s.roots)
			got, _, err := costGet(ctx, c)
			if err != nil {
				return fmt.Errorf("request of %s: %w", c.url, err)
			}
			if got != want {
				return fmt.Errorf("status of %s with %q in the file of %s: got %d, want %d", c.url, step.alias, pointer.name, got, want)
			}
		}
	}
	return nil
}

// costGet requests the readiness path of the application through a route
// and returns the status and the start of the body of the response. The
// path answers a fixed small response, and the application records nothing
// for it, so that the time of a request is spent in the ingress.
func costGet(ctx context.Context, c *client) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, costTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.url, "/")+readyPath, http.NoBody)
	if err != nil {
		return 0, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*int64(len(readyBody))))
	return resp.StatusCode, string(body), errors.Join(err, resp.Body.Close())
}

// processorTime returns the processor time that the ingress container has
// used since its start, and the part of it that was spent in the kernel,
// as the control group of the container accounts them. The file is read by
// exec in the container, which itself adds a little to both numbers.
func (s *server) processorTime(ctx context.Context) (total, kernel time.Duration, err error) {
	out, err := docker(ctx, commandTimeout, "exec", "--", s.ingress, "cat", "/sys/fs/cgroup/cpu.stat")
	if err != nil {
		return 0, 0, err
	}
	found := 0
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "usage_usec" && fields[0] != "system_usec" {
			continue
		}
		n, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("processor time of the ingress container: %w", err)
		}
		if fields[0] == "usage_usec" {
			total = time.Duration(n) * time.Microsecond
		} else {
			kernel = time.Duration(n) * time.Microsecond
		}
		found++
	}
	if found != 2 {
		return 0, 0, errors.New("processor time of the ingress container: no cpu.stat of a control group of version 2")
	}
	return total, kernel, nil
}

// machineTicks returns the time that all processors of the machine have
// spent since its start, and the part of it that was not idle, in the unit
// of the first line of /proc/stat.
func machineTicks() (busy, all int64, err error) {
	content, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	line, _, _ := strings.Cut(string(content), "\n")
	fields := strings.Fields(line)
	// user, nice, system, idle, iowait, irq, softirq, steal. The fields
	// after them are parts of the first two.
	if len(fields) < 9 || fields[0] != "cpu" {
		return 0, 0, fmt.Errorf("first line of /proc/stat: got %q", line)
	}
	for i, field := range fields[1:9] {
		n, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("first line of /proc/stat: %w", err)
		}
		all += n
		if i != 3 && i != 4 {
			busy += n
		}
	}
	return busy, all, nil
}

// machineProcessors returns the number of processors of the machine, which
// can be more than the test process may use.
func machineProcessors() (int, error) {
	content, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	count := 0
	for line := range strings.Lines(string(content)) {
		if name, _, _ := strings.Cut(line, " "); len(name) > 3 && strings.HasPrefix(name, "cpu") {
			count++
		}
	}
	return count, nil
}

// loadAverage returns the load average of the machine over one minute.
func loadAverage() (float64, error) {
	content, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(string(content), " ")
	return strconv.ParseFloat(first, 64)
}

// usage is a reading of the processor time of the ingress container and of
// the machine.
type usage struct {
	processor, kernel time.Duration
	busy, all         int64
}

func (s *server) usage(ctx context.Context) (usage, error) {
	var u usage
	var err error
	if u.processor, u.kernel, err = s.processorTime(ctx); err != nil {
		return u, err
	}
	u.busy, u.all, err = machineTicks()
	return u, err
}

// account enters into the run what was used between two readings.
func (r *costRun) account(before, after usage) error {
	r.processor, r.kernel = after.processor-before.processor, after.kernel-before.kernel
	if after.all > before.all {
		r.busy = float64(after.busy-before.busy) / float64(after.all-before.all)
	}
	var err error
	r.load, err = loadAverage()
	return err
}

// sender holds what one sender of a run observed.
type sender struct {
	latencies []time.Duration
	all       int
	sent      int
	failed    int
	late      int
	detail    string
}

// run puts load of one kind on one of the two routes: the given number of
// requests per second for the warm-up and the given time. The requests are
// sent at planned times by senders that each have one request in progress
// at a time. Nothing delays what the clients write: no latency is added.
// The processor time of the ingress container is read before the first
// request and after the last response, so it covers every request of the
// run.
func (b *costBench) run(ctx context.Context, k kind, fromFile bool, rate int, window time.Duration) (costRun, error) {
	s := b.server
	r := costRun{fromFile: fromFile, rate: rate, window: window}
	senders := min(max(rate/perSender, leastSenders), mostSenders)
	d := newDialer(netip.AddrPortFrom(s.address, 443).String(), 0)
	defer d.close()
	c := newClient(row{b.target(fromFile), k}, d, s.roots)
	defer c.transport.CloseIdleConnections()
	// Every sender keeps its connection.
	c.transport.MaxIdleConnsPerHost = senders

	before, err := s.usage(ctx)
	if err != nil {
		return r, err
	}
	start := time.Now()
	from := start.Add(costWarmUp)
	end := from.Add(window)
	observed := make([]sender, senders)
	var group sync.WaitGroup
	for i := range senders {
		group.Go(func() {
			o := &observed[i]
			o.latencies = make([]time.Duration, 0, int(window.Seconds()+1)*(rate/senders+1))
			for j := 0; ; j++ {
				// Request number n of the run is planned n intervals
				// after the start, and the senders take turns.
				planned := start.Add(time.Duration(int64(j*senders+i) * int64(time.Second) / int64(rate)))
				if !planned.Before(end) || !time.Now().Before(end) || !sleep(ctx, time.Until(planned)) {
					return
				}
				sent := time.Now()
				status, body, err := costGet(ctx, c)
				took := time.Since(sent)
				o.all++
				if err != nil || status != http.StatusOK || body != readyBody {
					o.failed++
					if o.detail == "" {
						o.detail = fmt.Sprintf("status %d, body %q, error %v", status, body, err)
					}
					continue
				}
				if sent.Before(from) {
					continue
				}
				o.sent++
				if sent.Sub(planned) > costLate {
					o.late++
				}
				o.latencies = append(o.latencies, took)
			}
		})
	}
	group.Wait()
	after, err := s.usage(ctx)
	if err != nil {
		return r, err
	}
	if err := context.Cause(ctx); err != nil {
		return r, err
	}

	var latencies []time.Duration
	for _, o := range observed {
		latencies = append(latencies, o.latencies...)
		r.all += o.all
		r.sent += o.sent
		r.failed += o.failed
		r.late += o.late
		if r.detail == "" {
			r.detail = o.detail
		}
	}
	slices.Sort(latencies)
	r.median, r.p95, r.p99 = quantile(latencies, 0.5), quantile(latencies, 0.95), quantile(latencies, 0.99)
	return r, r.account(before, after)
}

// idle reads what the ingress container uses in the time of a run without
// a request. The number bounds what the reading itself and the idle ingress
// add to the processor time of a run.
func (b *costBench) idle(ctx context.Context, d time.Duration) (time.Duration, error) {
	before, err := b.server.usage(ctx)
	if err != nil {
		return 0, err
	}
	if !sleep(ctx, d) {
		return 0, context.Cause(ctx)
	}
	after, err := b.server.usage(ctx)
	return after.processor - before.processor, err
}

// readPointer reads an upstream file with the calls of the provider of
// file placeholders of Caddy (F-732): the file is opened, read to its end
// through a limit of 1 MiB, and closed.
func readPointer(path string) (err error) {
	file, err := os.Open(path) //nolint:gosec // The path is a file that the harness wrote into a directory of the test.
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	content, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err == nil && len(content) == 0 {
		err = errors.New("the upstream file is empty")
	}
	return err
}

// bareRead times the read of an upstream file in the test process, outside
// a container, in batches. It returns the mean time of one read in the
// fastest batch and in the median batch.
func bareRead(path string) (least, median time.Duration, err error) {
	means := make([]time.Duration, 0, readBatches)
	for range readBatches {
		start := time.Now()
		for range readBatch {
			if err := readPointer(path); err != nil {
				return 0, 0, err
			}
		}
		means = append(means, time.Since(start)/readBatch)
	}
	slices.Sort(means)
	return means[0], quantile(means, 0.5), nil
}

// pacedRead times single reads of an upstream file in the test process, one
// every pacedInterval, as a process makes them that reads the file once for
// each request at a low rate: the processor has left the work between two
// reads. It returns the median time of one read.
func pacedRead(ctx context.Context, path string) (time.Duration, error) {
	times := make([]time.Duration, 0, pacedReads)
	for range pacedReads {
		if !sleep(ctx, pacedInterval) {
			return 0, context.Cause(ctx)
		}
		start := time.Now()
		if err := readPointer(path); err != nil {
			return 0, err
		}
		times = append(times, time.Since(start))
	}
	slices.Sort(times)
	return quantile(times, 0.5), nil
}

// describe logs the components and the machine of the measurement.
func (b *costBench) describe(ctx context.Context, t *testing.T, plan costPlan) {
	t.Helper()
	s := b.server
	caddy, err := docker(ctx, commandTimeout, "exec", "--", s.ingress, "caddy", "version")
	if err != nil {
		t.Fatalf("version of Caddy: %v", err)
	}
	// The first line of the build information names the Go version.
	build, err := docker(ctx, commandTimeout, "exec", "--", s.ingress, "caddy", "build-info")
	if err != nil {
		t.Fatalf("build information of Caddy: %v", err)
	}
	build, _, _ = strings.Cut(build, "\n")
	engine, err := docker(ctx, commandTimeout, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		t.Fatalf("version of the Docker Engine: %v", err)
	}
	processors, err := machineProcessors()
	if err != nil {
		t.Fatalf("processors of the machine: %v", err)
	}
	t.Logf("Caddy %s, built with %s, from %s; Docker Engine %s; %s/%s with %d processors, of which the test process may use %d; the server on processors %s",
		strings.TrimSpace(caddy), strings.Join(strings.Fields(build), " "), caddyImage, strings.TrimSpace(engine), runtime.GOOS, runtime.GOARCH, processors, runtime.NumCPU(), serverCPUs)
	t.Logf("clients over IPv4 with TLS; no latency is added in the clients; no switch and no reload during a run; "+
		"the application answers %q on %s and records nothing", readyBody, readyPath)

	pointer := filepath.Join(s.dir, pointerDir, "a")
	least, median, err := bareRead(pointer)
	if err != nil {
		t.Fatalf("read of an upstream file in the test process: %v", err)
	}
	paced, err := pacedRead(ctx, pointer)
	if err != nil {
		t.Fatalf("read of an upstream file in the test process: %v", err)
	}
	t.Logf("one read of an upstream file in the test process (open, read to the end, close): in batches of %d reads without a pause, a mean of %.2f microseconds in the fastest of %d batches and %.2f in the median batch; "+
		"with one read every %s, a median of %.2f microseconds over %d reads",
		readBatch, micro(least), readBatches, micro(median), pacedInterval, micro(paced), pacedReads)

	// The reading runs a program in the container, and the idle ingress
	// uses a little. Both are part of the processor time of every run.
	var readings []string
	for range idleReadings {
		used, err := b.idle(ctx, time.Second)
		if err != nil {
			t.Fatalf("processor time of the idle ingress: %v", err)
		}
		readings = append(readings, used.String())
	}
	length := costWarmUp + plan.time
	if plan.search {
		length = costWarmUp + searchTime
	}
	used, err := b.idle(ctx, length)
	if err != nil {
		t.Fatalf("processor time of the idle ingress: %v", err)
	}
	t.Logf("processor time of the ingress container without a request, the two readings included: %s in intervals of 1s, and %s in %s",
		strings.Join(readings, ", "), used, length)
}

// search raises the rate on the route with the written address step by
// step, until a step is not steady, and logs every step.
func (b *costBench) search(ctx context.Context, t *testing.T, k kind) {
	t.Helper()
	var text strings.Builder
	fmt.Fprintf(&text, "%6s  %-10s  %s\n", "rate", "", runHeading())
	for _, rate := range searchRates() {
		r, err := b.run(ctx, k, false, rate, searchTime)
		if err != nil {
			t.Fatalf("step of %d requests per second: %v", rate, err)
		}
		held := "steady"
		if !r.steady() {
			held = "not steady"
		}
		fmt.Fprintf(&text, "%6d  %-10s  %s\n", rate, held, r.text())
		if r.failed > 0 {
			t.Logf("first failed request at %d requests per second: %s", rate, r.detail)
		}
		if !r.steady() {
			break
		}
	}
	t.Logf("\n%s: steps of %s after %s of warm-up\n%s%s"+
		"steady: no failed request, at least %.0f %% of the rate reached, at most %.0f %% of the requests late\n",
		k, searchTime, costWarmUp, text.String(), runLegend(), 100*steadyShare, 100*lateShare)
}

// measure runs pairs of runs of one kind of load at one rate, one run on
// each route, and logs them with the differences of each pair. The order
// of the two routes alternates from pair to pair, and the routes exchange
// their host names after half of the pairs, so that a drift of the machine
// and a difference between the host names cancel out. A pair that is not
// counted, because a run did not hold its rate or other work disturbed the
// pair, is measured again.
func (b *costBench) measure(ctx context.Context, t *testing.T, k kind, rate int, plan costPlan) {
	t.Helper()
	first := b.swapped
	var pairs []costPair
	counted := 0
	for counted < plan.runs && len(pairs) < plan.runs*costAttempts {
		p := costPair{fileFirst: counted%2 == 1, swapped: first != (counted >= plan.runs/2)}
		b.arrange(ctx, t, p.swapped)
		for _, fromFile := range []bool{p.fileFirst, !p.fileFirst} {
			r, err := b.run(ctx, k, fromFile, rate, plan.time)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if r.failed > 0 {
				t.Logf("first failed request: %s", r.detail)
			}
			t.Logf("pair %d: %s", len(pairs)+1, r.text())
			if fromFile {
				p.file = r
			} else {
				p.written = r
			}
		}
		pairs = append(pairs, p)
		if p.counted() {
			counted++
		}
	}
	t.Logf("\n%s, %d requests per second: %d pairs of runs of %s after %s of warm-up\n%s",
		k, rate, len(pairs), plan.time, costWarmUp, costTable(pairs))
	if counted < plan.runs {
		t.Errorf("counted pairs of runs: got %d, want %d", counted, plan.runs)
	}
}

// TestUpstreamFileCost measures what it costs for each request that Caddy
// reads the upstream address of a route from a file, compared with an
// address written in its configuration: the latency of a request and the
// processor time of the ingress container. It runs on request.
func TestUpstreamFileCost(t *testing.T) {
	plan := readCostPlan(t)
	if deadline, limited := t.Deadline(); limited && time.Until(deadline) < plan.duration() {
		t.Fatalf("time until the deadline of the test: got %s, want %s or more; set -timeout", time.Until(deadline).Round(time.Second), plan.duration())
	}
	// An interrupt ends the test in order, so that its containers and
	// networks are removed.
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
	defer stop()
	b := newCostBench(ctx, t)
	b.describe(ctx, t, plan)

	kinds := []struct {
		name string
		kind kind
	}{
		{name: "http1_kept", kind: http1Kept},
		{name: "http2", kind: http2},
	}
	for _, tt := range kinds {
		t.Run(tt.name, func(t *testing.T) {
			if plan.search {
				b.search(ctx, t, tt.kind)
				return
			}
			for _, rate := range plan.rates {
				t.Run(strconv.Itoa(rate), func(t *testing.T) {
					b.measure(ctx, t, tt.kind, rate, plan)
				})
			}
		})
	}
}
