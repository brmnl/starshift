// Package switchtest measures what a traffic switch does to requests.
//
// The traffic switch of the ingress is a reload of Caddy. The harness of
// this package puts load on an application that is replaced and on an
// application of another project, switches the upstream by the reload of
// docs/design/ingress.md, section 3, and counts the failed requests by the
// kinds of ING-036. The files of the package that have no build tag hold
// the classification of the requests, which needs no external component.
// The harness itself needs Docker and carries the build tag "integration":
//
//	STARSHIFT_SWITCHTEST_FORM=short go test -tags integration -run TestTrafficSwitch ./internal/ingress/switchtest/ -v
//
// The measurement runs on request: without the environment variable
// STARSHIFT_SWITCHTEST_FORM the test is skipped. The value "short" makes 10
// switches, one every 15s. The value "full" selects the 100 switches of
// ING-036, one every 45s, which need -timeout 2h. The file
// switch_test.go names the other variables. The race detector slows the
// clients, which raises the number of requests that fail before they
// reach an upstream: a measured value is taken without it.
//
// The variable STARSHIFT_SWITCHTEST_MECHANISM selects another way of
// changing the upstream, for comparison with the reload. The file
// mechanism_test.go names the values.
//
// The test TestUpstreamFileCost measures what the mechanism "file" costs
// for each request while nothing is switched: the latency of a request and
// the processor time of the ingress container, on two routes that differ
// only in how the upstream is named. It runs on request, with a variable of
// its own that holds the rates in requests per second, and with the clients
// kept off the processors of the server:
//
//	STARSHIFT_SWITCHTEST_COST=100,1000 taskset -c 2,3 go test -tags integration -run TestUpstreamFileCost -timeout 2h ./internal/ingress/switchtest/ -v
//
// The file filecost_test.go names the other variables. The files cost.go
// and cost_test.go hold the numbers of a run and their spread, which need
// no external component.
package switchtest

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// window is the time before the readiness check passed and after the
// reported time of a switch in which a failed request that no application
// recorded counts as failed before it reached an upstream (ING-036).
const window = time.Second

// target is the application that a request is addressed to.
type target int

const (
	// targetA is the application that is replaced.
	targetA target = iota
	// targetB is the application of another project, which is not replaced.
	targetB
)

func (t target) String() string {
	if t == targetA {
		return "A"
	}
	return "B"
}

// kind is the kind of load that a request belongs to.
type kind int

const (
	// http1New is HTTP/1.1 with TLS and a new connection for each request.
	http1New kind = iota
	// http1Kept is HTTP/1.1 with TLS on connections that are kept open.
	http1Kept
	// http2 is HTTP/2.
	http2
)

func (k kind) String() string {
	switch k {
	case http1New:
		return "HTTP/1.1, new connection"
	case http1Kept:
		return "HTTP/1.1, kept connections"
	default:
		return "HTTP/2"
	}
}

// request is the outcome of one request of the load.
type request struct {
	id     string
	target target
	kind   kind
	post   bool
	// sent is the time at which the client began the request.
	sent time.Time
	// failure names what was wrong with the response. It is empty for a
	// complete and correct 2xx response.
	failure string
	// detail is the error of the client, where there was one.
	detail string
	// release is the release identifier that the response carried.
	release string
	// attempts is the number of times the client wrote the request. The
	// client library can send a request again without telling its caller.
	// Clients of the test do not retry, so a request that was written
	// more than once has failed.
	attempts int
	// recorded is the number of times an application recorded the
	// identifier of the request.
	recorded int
}

// failed reports whether the request has no complete and correct 2xx
// response to its first attempt.
func (r request) failed() bool {
	return r.failure != "" || r.attempts > 1
}

// cause names why the request has failed.
func (r request) cause() string {
	if r.failure == "" && r.attempts > 1 {
		return "answered after the client library sent the request again"
	}
	return r.failure
}

// reachedUpstream reports whether the failed first attempt of the request
// was passed to an upstream. Where the outcome of a repeated request does
// not tell which attempt an application recorded, the request counts as
// passed to an upstream.
func (r request) reachedUpstream() bool {
	if r.failure == "" && r.attempts > 1 {
		// The last attempt was answered by an application, which
		// recorded it. The first attempt was recorded only if every
		// attempt was.
		return r.recorded >= r.attempts
	}
	return r.recorded > 0
}

// switchTime holds the times of one traffic switch.
type switchTime struct {
	// release is the release that the switch made current.
	release string
	// ready is the time at which the readiness check of the new
	// application passed.
	ready time.Time
	// reported is the reported time of the switch: the reload, or the
	// change of another mechanism, returned.
	reported time.Time
}

// class is where a failed request failed.
type class int

const (
	// passed is a failed request that an application recorded.
	passed class = iota
	// outside is a failed request that no application recorded and that
	// was sent outside the window of every switch. It counts as passed to
	// an upstream.
	outside
	// before is a failed request that no application recorded and that
	// was sent inside the window of a switch: it failed before it reached
	// an upstream.
	before
)

func (c class) String() string {
	switch c {
	case passed:
		return "passed to an upstream"
	case outside:
		return "not recorded, outside the window"
	default:
		return "before an upstream"
	}
}

// classify returns the class of a failed request.
func classify(r request, switches []switchTime) class {
	if r.reachedUpstream() {
		return passed
	}
	for _, s := range switches {
		if !r.sent.Before(s.ready.Add(-window)) && !r.sent.After(s.reported.Add(window)) {
			return before
		}
	}
	return outside
}

// stale reports whether a request to the replaced application was answered
// by an old release although it was sent more than the window after the
// reported time of the switch that replaced that release.
func stale(r request, switches []switchTime) bool {
	if r.target != targetA || r.release == "" {
		return false
	}
	// The release before the first switch is in no entry: the first
	// switch replaced it.
	next := 0
	for i, s := range switches {
		if s.release == r.release {
			next = i + 1
			break
		}
	}
	return next < len(switches) && r.sent.After(switches[next].reported.Add(window))
}

// connection is the life of one WebSocket connection of B through the
// ingress.
type connection struct {
	opened time.Time
	ended  time.Time
	// closeFrame is true when the connection ended by a close frame.
	closeFrame bool
}

// regular reports whether the connection ended as ING-036 allows: by a
// close frame of the ingress after a change of its configuration. A change
// lies between the readiness check and the reported time of a switch; the
// close frame may follow the reported time by the window.
func (c connection) regular(switches []switchTime) bool {
	if !c.closeFrame {
		return false
	}
	for _, s := range switches {
		if c.opened.Before(s.reported) && !c.ended.Before(s.ready) && !c.ended.After(s.reported.Add(window)) {
			return true
		}
	}
	return false
}

// row identifies one line of the result: the load of one kind on one
// application.
type row struct {
	target target
	kind   kind
}

// counts holds the numbers of one row.
type counts struct {
	sent   int
	failed int
	// passed, outside and before count the failed requests by class.
	passed  int
	outside int
	before  int
	// repeated counts the failed requests that the client library wrote
	// more than once.
	repeated int
}

// other holds the failures of ING-036 that are not failed requests.
type other struct {
	// early counts the requests that a new application received before
	// its readiness check passed.
	early int
	// stale counts the requests answered by an old release more than the
	// window after the reported time of a switch.
	stale int
	// streams counts the server-sent event streams of B that were closed.
	streams int
	// sockets counts the WebSocket connections of B that ended other than
	// by a close frame after a change of the configuration, or that could
	// not be opened again.
	sockets int
}

func (o other) total() int {
	return o.early + o.stale + o.streams + o.sockets
}

// summary is the result of one period of load.
type summary struct {
	rows  map[row]counts
	other other
	// causes counts the failed requests by row, class and failure.
	causes map[string]int
	// delivered counts the requests that an application recorded more
	// often than the client wrote them: something between the client and
	// the application sent them again. ING-036 does not name this case, so
	// it is a measured value and no failure of the test. With the reload
	// of the design nothing sends a request again.
	delivered int
	// closed counts the WebSocket connections of B that the ingress closed
	// with a close frame after a change of its configuration, as ING-034
	// states. It is no failure. The harness sets it.
	closed int
}

// summarise classifies the requests of one period of load. The fields
// early, streams and sockets of the other failures are not derived from
// requests and are taken as given.
func summarise(requests []request, switches []switchTime, o other) summary {
	s := summary{rows: map[row]counts{}, other: o, causes: map[string]int{}}
	for _, r := range requests {
		key := row{r.target, r.kind}
		c := s.rows[key]
		c.sent++
		if stale(r, switches) {
			s.other.stale++
		}
		if r.attempts > 0 && r.recorded > r.attempts {
			s.delivered++
		}
		if r.failed() {
			c.failed++
			if r.attempts > 1 {
				c.repeated++
			}
			cl := classify(r, switches)
			switch cl {
			case passed:
				c.passed++
			case outside:
				c.outside++
			case before:
				c.before++
			}
			s.causes[fmt.Sprintf("%s, %s, %s: %s", r.target, r.kind, cl, r.cause())]++
		}
		s.rows[key] = c
	}
	return s
}

// total returns the sum of all rows.
func (s summary) total() counts {
	var sum counts
	for _, c := range s.rows {
		sum.sent += c.sent
		sum.failed += c.failed
		sum.passed += c.passed
		sum.outside += c.outside
		sum.before += c.before
		sum.repeated += c.repeated
	}
	return sum
}

// passedToUpstream returns the number of failed requests that count as
// passed to an upstream. The test of ING-036 passes only if it is zero and
// no other failure occurred.
func (s summary) passedToUpstream() int {
	sum := s.total()
	return sum.passed + sum.outside
}

// failures returns the number of failures of every kind: failed requests
// and other failures. A negative control is valid only if it is not zero.
func (s summary) failures() int {
	return s.total().failed + s.other.total()
}

// table returns the numbers of the summary as lines of text.
func (s summary) table() string {
	const (
		heading = "%-11s  %-26s  %8s  %6s  %6s  %7s  %6s  %8s\n"
		line    = "%-11s  %-26s  %8d  %6d  %6d  %7d  %6d  %8d\n"
	)
	var text strings.Builder
	fmt.Fprintf(&text, heading, "application", "kind", "sent", "failed", "passed", "outside", "before", "repeated")
	for _, key := range []row{
		{targetA, http1New},
		{targetA, http1Kept},
		{targetA, http2},
		{targetB, http1New},
		{targetB, http1Kept},
		{targetB, http2},
	} {
		c, found := s.rows[key]
		if !found {
			continue
		}
		fmt.Fprintf(&text, line, key.target, key.kind, c.sent, c.failed, c.passed, c.outside, c.before, c.repeated)
	}
	sum := s.total()
	fmt.Fprintf(&text, line, "all", "", sum.sent, sum.failed, sum.passed, sum.outside, sum.before, sum.repeated)
	text.WriteString("passed: failed, and an application recorded the request, so it was passed to an upstream\n" +
		"outside: failed, no application recorded the request, sent outside the window of every switch; counts as passed to an upstream\n" +
		"before: failed, no application recorded the request, sent inside the window of a switch: failed before it reached an upstream\n" +
		"repeated: of the failed requests, those that the client library wrote more than once\n")
	fmt.Fprintf(&text, "other failures: %d received before readiness, %d answered by an old release after a switch, %d event streams of B closed, %d WebSocket connections of B failed\n",
		s.other.early, s.other.stale, s.other.streams, s.other.sockets)
	fmt.Fprintf(&text, "sent again on the way: %d requests that an application recorded more often than the client wrote them\n", s.delivered)
	fmt.Fprintf(&text, "closed at a change: %d WebSocket connections of B that the ingress closed with a close frame\n", s.closed)
	causes := make([]string, 0, len(s.causes))
	for cause, n := range s.causes {
		causes = append(causes, fmt.Sprintf("%6d  %s", n, cause))
	}
	slices.Sort(causes)
	for _, cause := range causes {
		text.WriteString(cause + "\n")
	}
	return text.String()
}
