package switchtest

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// steadyShare is the share of its rate that a run must reach, and lateShare
// the share of its requests that may be sent late, for the run to count as
// steady. A request is late when it is sent more than costLate after its
// planned time.
const (
	steadyShare = 0.99
	lateShare   = 0.01
	costLate    = 10 * time.Millisecond
	// busyBound is the difference between the busy shares of the machine
	// in the two runs of a pair above which other work on the machine has
	// disturbed the pair.
	busyBound = 0.10
)

// costRun is the outcome of one run of load on one route of the measurement
// of TestUpstreamFileCost.
type costRun struct {
	// fromFile is true for the route whose upstream address Caddy reads
	// from a file, and false for the route whose address is written in the
	// configuration.
	fromFile bool
	// rate is the number of requests per second that the run aimed at, and
	// window the time over which its requests were measured.
	rate   int
	window time.Duration
	// sent counts the requests that were sent inside the window, late those
	// of them that were sent later than planned, and failed the requests of
	// the whole run, the warm-up included, that had no correct response.
	sent   int
	failed int
	late   int
	// median, p95 and p99 are percentiles of the time from the sending of a
	// request to the end of its response, over the requests of the window.
	median time.Duration
	p95    time.Duration
	p99    time.Duration
	// all counts the requests of the whole run. processor is the processor
	// time that the ingress container used during the whole run, and kernel
	// the part of it that was spent in the kernel.
	all       int
	processor time.Duration
	kernel    time.Duration
	// load is the load average of the machine over one minute at the end of
	// the run, and busy the share of the time of all its processors that was
	// not idle during the run.
	load float64
	busy float64
	// detail describes the first failed request of the run.
	detail string
}

// reached returns the requests per second that the run sent in its window.
func (r costRun) reached() float64 {
	if r.window <= 0 {
		return 0
	}
	return float64(r.sent) / r.window.Seconds()
}

// steady reports whether the run held its rate: every response was correct,
// the rate was reached, and few requests were sent late.
func (r costRun) steady() bool {
	return r.failed == 0 && r.sent > 0 &&
		r.reached() >= steadyShare*float64(r.rate) &&
		float64(r.late) <= lateShare*float64(r.sent)
}

// perRequest returns the processor time of the ingress container for each
// request of the run, and the part of it spent in the kernel, in
// microseconds.
func (r costRun) perRequest() (processor, kernel float64) {
	if r.all == 0 {
		return 0, 0
	}
	return micro(r.processor) / float64(r.all), micro(r.kernel) / float64(r.all)
}

// micro returns the duration in microseconds.
func micro(d time.Duration) float64 {
	return float64(d) / float64(time.Microsecond)
}

// quantile returns the smallest of the sorted durations that is not below
// the share q of them (the nearest rank). It returns zero for no durations.
func quantile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(q * float64(len(sorted))))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

// costPair holds two runs under the same load, one after the other: one on
// the route with the written upstream address and one on the route that
// reads it from a file.
type costPair struct {
	written costRun
	file    costRun
	// fileFirst is true when the run on the route with the file came first.
	fileFirst bool
	// swapped is true when the two routes had exchanged their host names.
	swapped bool
}

// steady reports whether both runs of the pair held their rate.
func (p costPair) steady() bool {
	return p.written.steady() && p.file.steady()
}

// disturbed reports whether other work on the machine changed between the
// two runs of the pair: the busy shares of the machine differ by more than
// busyBound. The rule does not look at what the runs measured.
func (p costPair) disturbed() bool {
	return math.Abs(p.written.busy-p.file.busy) > busyBound
}

// counted reports whether the pair enters the spread of the differences:
// both runs held their rate, and the pair was not disturbed.
func (p costPair) counted() bool {
	return p.steady() && !p.disturbed()
}

// differences returns what the route with the file adds in the pair, in
// microseconds: to the median, to the 95th and to the 99th percentile of
// the latency, to the processor time for each request and to its part in
// the kernel.
func (p costPair) differences() [5]float64 {
	writtenProcessor, writtenKernel := p.written.perRequest()
	fileProcessor, fileKernel := p.file.perRequest()
	return [5]float64{
		micro(p.file.median - p.written.median),
		micro(p.file.p95 - p.written.p95),
		micro(p.file.p99 - p.written.p99),
		fileProcessor - writtenProcessor,
		fileKernel - writtenKernel,
	}
}

// costSpread describes a series of values.
type costSpread struct {
	n         int
	mean      float64
	median    float64
	least     float64
	most      float64
	deviation float64
}

// spreadOf returns the spread of the values. The deviation is the standard
// deviation of a sample; it is zero for fewer than two values.
func spreadOf(values []float64) costSpread {
	s := costSpread{n: len(values)}
	if s.n == 0 {
		return s
	}
	sorted := slices.Sorted(slices.Values(values))
	s.least, s.most = sorted[0], sorted[s.n-1]
	s.median = (sorted[(s.n-1)/2] + sorted[s.n/2]) / 2
	for _, v := range values {
		s.mean += v
	}
	s.mean /= float64(s.n)
	if s.n > 1 {
		var squares float64
		for _, v := range values {
			squares += (v - s.mean) * (v - s.mean)
		}
		s.deviation = math.Sqrt(squares / float64(s.n-1))
	}
	return s
}

// interval returns half the width of the interval around the mean that
// holds the true mean with a confidence of 95 %, if the values are
// independent and normally distributed: the quantile of the t distribution
// times the standard error. It is infinite for fewer than two values.
func (s costSpread) interval() float64 {
	if s.n < 2 {
		return math.Inf(1)
	}
	// The quantile 0.975 of the t distribution, by degrees of freedom from
	// 1 to 30. Above 30 the value of 30 is used, which is slightly wide.
	quantiles := [...]float64{
		12.706, 4.303, 3.182, 2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228,
		2.201, 2.179, 2.160, 2.145, 2.131, 2.120, 2.110, 2.101, 2.093, 2.086,
		2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052, 2.048, 2.045, 2.042,
	}
	return quantiles[min(s.n-1, len(quantiles))-1] * s.deviation / math.Sqrt(float64(s.n))
}

// runHeading returns the heading of the columns that the method text of a
// run fills.
func runHeading() string {
	return fmt.Sprintf("%-8s  %8s  %6s  %6s  %9s  %9s  %9s  %9s  %9s  %9s  %5s  %4s",
		"upstream", "sent", "failed", "late", "reached/s", "median", "p95", "p99", "processor", "kernel", "load", "busy")
}

// text returns the numbers of the run as one line.
func (r costRun) text() string {
	upstream := "written"
	if r.fromFile {
		upstream = "file"
	}
	processor, kernel := r.perRequest()
	return fmt.Sprintf("%-8s  %8d  %6d  %6d  %9.1f  %9.1f  %9.1f  %9.1f  %9.1f  %9.1f  %5.1f  %3.0f%%",
		upstream, r.sent, r.failed, r.late, r.reached(), micro(r.median), micro(r.p95), micro(r.p99), processor, kernel, r.load, 100*r.busy)
}

// runLegend explains the columns of a run.
func runLegend() string {
	return "median, p95, p99: time from the sending of a request to the end of its response, in microseconds\n" +
		"processor, kernel: processor time of the ingress container for each request of the run, and its part in the kernel, in microseconds\n" +
		"late: requests sent more than " + costLate.String() + " after their planned time\n" +
		"load, busy: load average of the machine over one minute at the end of the run, and share of the time of its processors that was not idle\n"
}

// costTable returns the runs of the pairs and the differences of each pair
// as lines of text. A pair that is not counted is listed and marked, and is
// left out of the spread of the differences.
func costTable(pairs []costPair) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%4s  %-6s  %-5s  %s\n", "pair", "order", "hosts", runHeading())
	for i, p := range pairs {
		runs := []costRun{p.written, p.file}
		if p.fileFirst {
			slices.Reverse(runs)
		}
		hosts := "a, b"
		if p.swapped {
			hosts = "b, a"
		}
		for j, r := range runs {
			fmt.Fprintf(&text, "%4d  %-6s  %-5s  %s\n", i+1, []string{"first", "second"}[j], hosts, r.text())
		}
	}
	text.WriteString("hosts: the host names of the route with the written address and of the route with the file\n" + runLegend())

	const (
		differenceHeading = "%-15s  %9s  %9s  %9s  %9s  %9s\n"
		differenceLine    = "%-15s  %9.1f  %9.1f  %9.1f  %9.1f  %9.1f\n"
	)
	text.WriteString("the route with the file minus the route with the written address, in microseconds:\n")
	fmt.Fprintf(&text, differenceHeading, "pair", "median", "p95", "p99", "processor", "kernel")
	var columns [5][]float64
	for i, p := range pairs {
		d := p.differences()
		name := strconv.Itoa(i + 1)
		switch {
		case !p.steady():
			name += ", not steady"
		case p.disturbed():
			name += ", disturbed"
		default:
			for c := range columns {
				columns[c] = append(columns[c], d[c])
			}
		}
		fmt.Fprintf(&text, differenceLine, name, d[0], d[1], d[2], d[3], d[4])
	}
	var spreads [5]costSpread
	for c := range columns {
		spreads[c] = spreadOf(columns[c])
	}
	rows := []struct {
		name  string
		value func(costSpread) float64
	}{
		{"mean", func(s costSpread) float64 { return s.mean }},
		{"95 % interval", costSpread.interval},
		{"median", func(s costSpread) float64 { return s.median }},
		{"least", func(s costSpread) float64 { return s.least }},
		{"most", func(s costSpread) float64 { return s.most }},
		{"deviation", func(s costSpread) float64 { return s.deviation }},
	}
	for _, row := range rows {
		fmt.Fprintf(&text, differenceLine, row.name, row.value(spreads[0]), row.value(spreads[1]), row.value(spreads[2]), row.value(spreads[3]), row.value(spreads[4]))
	}
	fmt.Fprintf(&text, "pairs in the spread: %d of %d; 95 %% interval: half the width of the interval around the mean\n"+
		"not steady: a run of the pair had a failed request, reached less than %.0f %% of the rate, or sent more than %.0f %% of its requests late\n"+
		"disturbed: the busy shares of the machine in the two runs of the pair differ by more than %.0f points\n",
		spreads[0].n, len(pairs), 100*steadyShare, 100*lateShare, 100*busyBound)
	return text.String()
}
