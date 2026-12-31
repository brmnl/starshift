package switchtest

import (
	"math"
	"strings"
	"testing"
	"time"
)

// near reports whether two numbers differ by less than a thousandth.
func near(got, want float64) bool {
	return math.Abs(got-want) < 0.001
}

func TestQuantile(t *testing.T) {
	hundred := make([]time.Duration, 100)
	for i := range hundred {
		hundred[i] = time.Duration(i+1) * time.Microsecond
	}
	tests := []struct {
		name   string
		sorted []time.Duration
		q      float64
		want   time.Duration
	}{
		{name: "no_durations", sorted: nil, q: 0.5, want: 0},
		{name: "one_duration", sorted: []time.Duration{7}, q: 0.99, want: 7},
		{name: "median_of_an_even_number", sorted: []time.Duration{1, 2, 3, 4}, q: 0.5, want: 2},
		{name: "median_of_an_odd_number", sorted: []time.Duration{1, 2, 3, 4, 5}, q: 0.5, want: 3},
		{name: "median_of_100", sorted: hundred, q: 0.5, want: 50 * time.Microsecond},
		{name: "95th_percentile_of_100", sorted: hundred, q: 0.95, want: 95 * time.Microsecond},
		{name: "99th_percentile_of_100", sorted: hundred, q: 0.99, want: 99 * time.Microsecond},
		{name: "99th_percentile_of_4", sorted: []time.Duration{1, 2, 3, 4}, q: 0.99, want: 4},
		{name: "share_of_zero", sorted: []time.Duration{1, 2, 3, 4}, q: 0, want: 1},
		{name: "share_of_one", sorted: []time.Duration{1, 2, 3, 4}, q: 1, want: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := quantile(tt.sorted, tt.q); got != tt.want {
				t.Errorf("quantile(): got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestSpreadOf(t *testing.T) {
	tests := []struct {
		name   string
		values []float64
		want   costSpread
		// interval is the wanted half width of the interval; it is infinite
		// for fewer than two values.
		interval float64
	}{
		{name: "no_values", values: nil, want: costSpread{}, interval: math.Inf(1)},
		{name: "one_value", values: []float64{3}, want: costSpread{n: 1, mean: 3, median: 3, least: 3, most: 3}, interval: math.Inf(1)},
		{
			name: "two_values", values: []float64{1, 3},
			want: costSpread{n: 2, mean: 2, median: 2, least: 1, most: 3, deviation: math.Sqrt2},
			// 12.706 times the deviation, divided by the root of 2.
			interval: 12.706,
		},
		{
			name: "five_values", values: []float64{4, -2, 2, 0, 6},
			want: costSpread{n: 5, mean: 2, median: 2, least: -2, most: 6, deviation: math.Sqrt(10)},
			// 2.776 times the deviation, divided by the root of 5.
			interval: 2.776 * math.Sqrt2,
		},
		{
			name: "more_values_than_the_table_of_quantiles", values: append(make([]float64, 20), slicesRepeat(2, 20)...),
			want: costSpread{n: 40, mean: 1, median: 1, least: 0, most: 2, deviation: math.Sqrt(40.0 / 39.0)},
			// The quantile of 30 degrees of freedom.
			interval: 2.042 * math.Sqrt(40.0/39.0) / math.Sqrt(40),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := spreadOf(tt.values)
			if got.n != tt.want.n || !near(got.mean, tt.want.mean) || !near(got.median, tt.want.median) ||
				!near(got.least, tt.want.least) || !near(got.most, tt.want.most) || !near(got.deviation, tt.want.deviation) {
				t.Errorf("spreadOf(): got %+v, want %+v", got, tt.want)
			}
			if got := got.interval(); got != tt.interval && !near(got, tt.interval) {
				t.Errorf("interval(): got %v, want %v", got, tt.interval)
			}
		})
	}
}

// slicesRepeat returns a slice that holds the value n times.
func slicesRepeat(value float64, n int) []float64 {
	values := make([]float64, n)
	for i := range values {
		values[i] = value
	}
	return values
}

func TestCostRun_Steady(t *testing.T) {
	steady := costRun{rate: 100, window: 10 * time.Second, sent: 1000, all: 1300}
	tests := []struct {
		name   string
		change func(*costRun)
		want   bool
	}{
		{name: "rate_reached", change: func(*costRun) {}, want: true},
		{name: "rate_reached_at_the_bound", change: func(r *costRun) { r.sent = 990 }, want: true},
		{name: "rate_not_reached", change: func(r *costRun) { r.sent = 989 }, want: false},
		{name: "late_at_the_bound", change: func(r *costRun) { r.late = 10 }, want: true},
		{name: "too_many_late", change: func(r *costRun) { r.late = 11 }, want: false},
		{name: "failed_request", change: func(r *costRun) { r.failed = 1 }, want: false},
		{name: "nothing_sent", change: func(r *costRun) { r.sent, r.rate = 0, 0 }, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := steady
			tt.change(&r)
			if got := r.steady(); got != tt.want {
				t.Errorf("steady(): got %t, want %t", got, tt.want)
			}
		})
	}
}

func TestCostPair_Counted(t *testing.T) {
	steady := costRun{rate: 100, window: 10 * time.Second, sent: 1000, all: 1300, busy: 0.5}
	tests := []struct {
		name string
		// busy is the busy share of the machine in the run on the route
		// with the file, and sent the number of its requests.
		busy float64
		sent int
		want bool
	}{
		{name: "same_busy_share", busy: 0.5, sent: 1000, want: true},
		{name: "busier_at_the_bound", busy: 0.6, sent: 1000, want: true},
		{name: "busier_above_the_bound", busy: 0.61, sent: 1000, want: false},
		{name: "less_busy_above_the_bound", busy: 0.39, sent: 1000, want: false},
		{name: "not_steady", busy: 0.5, sent: 900, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := costPair{written: steady, file: steady}
			p.file.busy, p.file.sent = tt.busy, tt.sent
			if got := p.counted(); got != tt.want {
				t.Errorf("counted(): got %t, want %t", got, tt.want)
			}
		})
	}
}

func TestCostRun_PerRequest(t *testing.T) {
	tests := []struct {
		name          string
		run           costRun
		wantProcessor float64
		wantKernel    float64
	}{
		{name: "no_request", run: costRun{processor: time.Second}},
		{
			name:          "requests_of_the_whole_run",
			run:           costRun{sent: 1000, all: 2000, processor: 500 * time.Millisecond, kernel: 100 * time.Millisecond},
			wantProcessor: 250, wantKernel: 50,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			processor, kernel := tt.run.perRequest()
			if !near(processor, tt.wantProcessor) || !near(kernel, tt.wantKernel) {
				t.Errorf("perRequest(): got %v and %v, want %v and %v", processor, kernel, tt.wantProcessor, tt.wantKernel)
			}
		})
	}
}

func TestCostTable(t *testing.T) {
	// run returns a steady run with the given latencies and processor time
	// for each request, in microseconds.
	run := func(fromFile bool, median, p99, processor int) costRun {
		return costRun{
			fromFile: fromFile, rate: 100, window: 10 * time.Second, sent: 1000, all: 1000,
			median: time.Duration(median) * time.Microsecond, p95: time.Duration(median+100) * time.Microsecond, p99: time.Duration(p99) * time.Microsecond,
			processor: time.Duration(processor) * time.Millisecond, kernel: time.Duration(processor/2) * time.Millisecond,
			load: 1.5, busy: 0.25,
		}
	}
	unsteady := run(true, 9000, 9000, 900)
	unsteady.sent = 500
	busier := run(true, 1500, 3500, 300)
	busier.busy = 0.36
	pairs := []costPair{
		{written: run(false, 1000, 3000, 200), file: run(true, 1010, 3040, 206)},
		{written: run(false, 1000, 3000, 200), file: run(true, 1030, 2980, 210), fileFirst: true},
		{written: run(false, 1000, 3000, 200), file: unsteady, swapped: true},
		{written: run(false, 1000, 3000, 200), file: busier, swapped: true},
	}
	got := costTable(pairs)

	// Fields compares by fields, so that the widths of the columns do not
	// matter.
	wantLines := []string{
		"1 first a, b written 1000 0 0 100.0 1000.0 1100.0 3000.0 200.0 100.0 1.5 25%",
		"1 second a, b file 1000 0 0 100.0 1010.0 1110.0 3040.0 206.0 103.0 1.5 25%",
		"2 first a, b file 1000 0 0 100.0 1030.0 1130.0 2980.0 210.0 105.0 1.5 25%",
		"2 second a, b written 1000 0 0 100.0 1000.0 1100.0 3000.0 200.0 100.0 1.5 25%",
		"3 second b, a file 500 0 0 50.0 9000.0 9100.0 9000.0 900.0 450.0 1.5 25%",
		"1 10.0 10.0 40.0 6.0 3.0",
		"2 30.0 30.0 -20.0 10.0 5.0",
		"3, not steady 8000.0 8000.0 6000.0 700.0 350.0",
		"4 first b, a written 1000 0 0 100.0 1000.0 1100.0 3000.0 200.0 100.0 1.5 25%",
		"4 second b, a file 1000 0 0 100.0 1500.0 1600.0 3500.0 300.0 150.0 1.5 36%",
		"4, disturbed 500.0 500.0 500.0 100.0 50.0",
		"mean 20.0 20.0 10.0 8.0 4.0",
		"median 20.0 20.0 10.0 8.0 4.0",
		"least 10.0 10.0 -20.0 6.0 3.0",
		"most 30.0 30.0 40.0 10.0 5.0",
		"pairs in the spread: 2 of 4; 95 % interval: half the width of the interval around the mean",
	}
	lines := map[string]bool{}
	for line := range strings.Lines(got) {
		lines[strings.Join(strings.Fields(line), " ")] = true
	}
	for _, want := range wantLines {
		if !lines[want] {
			t.Errorf("costTable(): no line %q in\n%s", want, got)
		}
	}
}
