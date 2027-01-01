package ingress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// adminAddress is the address of the administration endpoint in the
// ingress container. It is the address 127.0.0.1 and never the name
// localhost: the name also stands for the IPv6 loopback address, and wget
// tries one address (F-884).
const adminAddress = "http://127.0.0.1:2019"

// Module states the line and the version of a switch module.
type Module struct {
	Line    int    `json:"line"`
	Version string `json:"version"`
}

// Target is one container of a service as the switch module knows it
// (docs/design/ingress.md, section 3.1).
type Target struct {
	// ID is the identity that the module gave the target.
	ID string `json:"id"`
	// Upstream is the upstream alias of the container.
	Upstream string `json:"upstream"`
	// Leases is the number of requests that the module counts against
	// the target.
	Leases int `json:"leases"`
}

// Loaded is the answer of the switch module to the request "load".
type Loaded struct {
	Module Module `json:"module"`
	// Current is the current target of the service.
	Current Target `json:"current"`
	// Replaced is the target that this load replaced, or nil when the
	// load changed nothing.
	Replaced *Target `json:"replaced"`
	// Draining lists every former target that still has a lease.
	Draining []Target `json:"draining"`
	// Unknown states that the module knows no such service: no loaded
	// configuration names it, and nothing is to drain.
	Unknown bool `json:"-"`
}

// Former returns the target of an upstream alias among the targets that
// a load replaced or that still have a lease.
func (l Loaded) Former(alias string) (Target, bool) {
	if l.Replaced != nil && l.Replaced.Upstream == alias {
		return *l.Replaced, true
	}
	for _, target := range l.Draining {
		if target.Upstream == alias {
			return target, true
		}
	}
	return Target{}, false
}

// ModuleService is what the answer "state" holds for one service.
type ModuleService struct {
	App      string   `json:"app"`
	Service  string   `json:"service"`
	Current  *Target  `json:"current"`
	Draining []Target `json:"draining"`
	Fault    *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"fault"`
}

// ModuleState is the answer of the switch module to the request "state".
type ModuleState struct {
	Module   Module          `json:"module"`
	Services []ModuleService `json:"services"`
}

// FaultError reports that the switch module could not read a pointer
// file: it answered "load" with the status 422, and nothing has changed
// (ING-049).
type FaultError struct {
	// App and Service name the service.
	App     string
	Service string
}

// Error names the service.
func (e *FaultError) Error() string {
	return fmt.Sprintf("the switch module could not read the pointer file of %s in %s", e.Service, e.App)
}

// errNoModule is the cause of a request that the ingress answered as one
// that knows no switch module: the paths of the module are not served.
var errNoModule = errors.New("the ingress serves no request of the switch module")

// statusOf returns the HTTP status that wget reported for a response on
// its standard error, or zero when it reported none. With the option -S
// it writes the status line of every response; without it, it names the
// status of a response that is an error (F-1002).
func statusOf(stderr []byte) int {
	scanner := bufio.NewScanner(bytes.NewReader(stderr))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if at := strings.Index(line, "HTTP/"); at >= 0 {
			fields := strings.Fields(line[at:])
			if len(fields) >= 2 {
				if status, err := strconv.Atoi(fields[1]); err == nil && status >= 100 && status <= 599 {
					return status
				}
			}
		}
	}
	return 0
}

// moduleURL returns the address of a request to the switch module.
func moduleURL(request string, parameters ...string) string {
	query := url.Values{}
	for i := 0; i+1 < len(parameters); i += 2 {
		query.Set(parameters[i], parameters[i+1])
	}
	address := adminAddress + "/starshift/" + request
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	return address
}

// ask sends one request to the switch module by exec and returns the
// body of the answer and its status. A status of zero with a nil error
// means that wget reported no response.
func (s *Server) ask(ctx context.Context, container string, limit time.Duration, post bool, address string) ([]byte, int, error) {
	command := []string{"wget", "-q", "-O", "-", "-T", strconv.Itoa(int(moduleTimeout / time.Second))}
	if post {
		command = append(command, "--post-data", "")
	}
	command = append(command, address)
	result, err := s.exec(ctx, container, limit, true, command...)
	if err != nil {
		return nil, 0, err
	}
	if result.code == 0 {
		return result.stdout, 200, nil
	}
	return nil, statusOf(result.stderr), nil
}

// Load asks the switch module to read the pointer file of a service and
// returns its answer (docs/design/ingress.md, sections 3.1 and 4.1, step
// 6). The request names no container: the module then forwards as the
// file says, and a request that runs late can do no harm. A service that
// the module does not know is no error: nothing is to drain.
func (s *Server) Load(ctx context.Context, container, app, service string) (Loaded, error) {
	body, status, err := s.ask(ctx, container, moduleTimeout+requestTimeout, true, moduleURL("load", "app", app, "service", service))
	if err != nil {
		return Loaded{}, err
	}
	switch status {
	case 200:
		var answer Loaded
		if err := json.Unmarshal(body, &answer); err != nil || answer.Current.ID == "" {
			return Loaded{}, fmt.Errorf("the answer of the switch module to the request load is not of its form")
		}
		return answer, nil
	case 404:
		// The module answers a service that no configuration names with
		// 404 and the code service_unknown. An ingress without the
		// module answers every path of it with 404 as well, so the two
		// are told apart by the request "state", which the caller made
		// in its preflight phase.
		return Loaded{Unknown: true}, nil
	case 422:
		return Loaded{}, &FaultError{App: app, Service: service}
	}
	return Loaded{}, fmt.Errorf("the switch module answered the request load with the status %d", status)
}

// State asks the switch module for its state. The error wraps errNoModule
// when the ingress serves no such request, which is the case of an image
// without the module.
func (s *Server) State(ctx context.Context, container string) (ModuleState, error) {
	body, status, err := s.ask(ctx, container, moduleTimeout+requestTimeout, false, moduleURL("state"))
	if err != nil {
		return ModuleState{}, err
	}
	switch status {
	case 200:
		var answer ModuleState
		if err := json.Unmarshal(body, &answer); err != nil || answer.Module.Line == 0 {
			return ModuleState{}, fmt.Errorf("%w: the answer to the request state is not of its form", errNoModule)
		}
		return answer, nil
	case 404:
		return ModuleState{}, errNoModule
	}
	return ModuleState{}, fmt.Errorf("the ingress answered the request state with the status %d", status)
}

// idle asks the switch module once whether a target still has a lease,
// with a wait. It returns the number of leases.
func (s *Server) idle(ctx context.Context, container, app, service, target string, wait time.Duration) (idle bool, leases int, err error) {
	address := moduleURL("idle", "app", app, "service", service, "target", target, "wait", wait.String())
	body, status, err := s.ask(ctx, container, wait+moduleTimeout, false, address)
	if err != nil {
		return false, 0, err
	}
	if status != 200 {
		return false, 0, fmt.Errorf("the switch module answered the request idle with the status %d", status)
	}
	var answer struct {
		Idle   bool `json:"idle"`
		Leases int  `json:"leases"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return false, 0, fmt.Errorf("the answer of the switch module to the request idle is not of its form")
	}
	return answer.Idle, answer.Leases, nil
}

// Drained is how a drain ended.
type Drained struct {
	// Idle states that the module answered that no lease is left.
	Idle bool
	// Leases is the number of requests still in flight at the end of a
	// drain that ended by its timeout, as the module reported them last.
	// It is -1 when no answer could be read.
	Leases int
}

// Drain waits until no request that the ingress admitted to a target is
// left (docs/design/ingress.md, section 8; ING-032). It asks the module
// "idle" for the target by its identity, with a wait of 5s, and repeats
// the question. The drain ends at the first answer that no lease is
// left, when running reports that the container no longer runs, or when
// the timeout has passed; when no answer can be read, it lasts the full
// timeout. A drain that ends by its timeout is no failure.
//
// The wait ends with ctx as well: an error is the cause of that end.
func (s *Server) Drain(ctx context.Context, container, app, service string, target Target, timeout time.Duration, running func(ctx context.Context) bool) (Drained, error) {
	result := Drained{Leases: -1}
	if timeout <= 0 {
		return result, nil
	}
	end := s.Clock.Now().Add(timeout)
	for {
		left := end.Sub(s.Clock.Now())
		if left <= 0 {
			return result, nil
		}
		wait := min(idleWait, left.Truncate(time.Millisecond))
		if wait <= 0 {
			return result, nil
		}
		began := s.Clock.Now()
		idle, leases, err := s.idle(ctx, container, app, service, target.ID, wait)
		switch {
		case err == nil && idle:
			return Drained{Idle: true}, nil
		case err == nil:
			result.Leases = leases
		case lost(err):
			return result, err
		}
		if cause := context.Cause(ctx); cause != nil {
			return result, cause
		}
		if running != nil && !running(ctx) {
			return result, nil
		}
		// An answer that came at once, such as an error, is followed by
		// a pause, so that the questions do not follow each other
		// without a wait.
		if spent := s.Clock.Now().Sub(began); spent < pause {
			if err := s.Clock.Sleep(ctx, min(pause-spent, end.Sub(s.Clock.Now()))); err != nil {
				return result, err
			}
		}
	}
}

// Probe is one HTTP request of the readiness check of a service with a
// route (docs/spec/08-services.md, SVC-016).
type Probe struct {
	// Alias is the upstream alias of the new container, and Port the
	// port of the request.
	Alias string
	Port  int
	// Path is the path with its optional query, Head makes the request a
	// HEAD request, and Headers holds the request headers.
	Path    string
	Head    bool
	Headers map[string]string
	// Timeout is the time allowed for the probe.
	Timeout time.Duration
}

// Answer is the outcome of one probe.
type Answer struct {
	// Status is the status of the response, or zero when none arrived.
	Status int
	// Detail states why no response arrived.
	Detail string
}

// probeProgram is the subcommand of the switch module that sends a probe
// and makes a connection check (docs/design/ingress.md, section 3).
const probeProgram = "starshift-probe"

// probeResult is the line that the subcommand writes.
type probeResult struct {
	Line      int   `json:"line"`
	Status    *int  `json:"status"`
	Connected *bool `json:"connected"`
	// Certificate is the result of a certificate check.
	Certificate *bool  `json:"certificate"`
	Error       string `json:"error"`
}

// runProbe runs the subcommand with the arguments in the ingress
// container and returns its result. A result that cannot be read is an
// error that names what the subcommand wrote.
func (s *Server) runProbe(ctx context.Context, container string, timeout time.Duration, arguments ...string) (probeResult, error) {
	command := append([]string{"caddy", probeProgram}, arguments...)
	command = append(command, "--timeout", timeout.String())
	result, err := s.exec(ctx, container, timeout+requestTimeout, true, command...)
	if err != nil {
		return probeResult{}, err
	}
	var read probeResult
	if result.code != 0 || json.Unmarshal(bytes.TrimSpace(result.stdout), &read) != nil || read.Line == 0 {
		return probeResult{}, fmt.Errorf("caddy %s ended with the status %d and wrote %q: %s", probeProgram, result.code, shortened(result.stdout), shortened(result.stderr))
	}
	return read, nil
}

// shortened returns the start of a text that a process in the container
// wrote, without surrounding space.
func shortened(text []byte) string {
	const limit = 300
	text = bytes.TrimSpace(text)
	if len(text) > limit {
		return string(text[:limit]) + "..."
	}
	return string(text)
}

// Probe sends one HTTP request to a container from inside the ingress
// container, addressed to its upstream alias, and returns the status of
// the response (ING-031, SVC-016). The request passes through no route.
// The subcommand starshift-probe of the switch module sends it and never
// follows a redirect: the status is that of the first response.
func (s *Server) Probe(ctx context.Context, container string, probe Probe) (Answer, error) {
	method := "GET"
	if probe.Head {
		method = "HEAD"
	}
	arguments := []string{"--address", net.JoinHostPort(probe.Alias, strconv.Itoa(probe.Port)), "--method", method, "--path", probe.Path}
	names := make([]string, 0, len(probe.Headers))
	for name := range probe.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		arguments = append(arguments, "--header", name+": "+probe.Headers[name])
	}
	read, err := s.runProbe(ctx, container, probe.Timeout, arguments...)
	switch {
	case err != nil:
		return Answer{}, err
	case read.Status == nil:
		return Answer{}, fmt.Errorf("caddy %s wrote no status", probeProgram)
	}
	return Answer{Status: *read.Status, Detail: read.Error}, nil
}

// Connect verifies from inside the ingress container that a TCP
// connection to a port of a container can be opened (ING-031). It
// returns why it could not.
func (s *Server) Connect(ctx context.Context, container, alias string, port int, timeout time.Duration) (bool, string, error) {
	read, err := s.runProbe(ctx, container, timeout, "--address", net.JoinHostPort(alias, strconv.Itoa(port)), "--connect")
	switch {
	case err != nil:
		return false, "", err
	case read.Connected == nil:
		return false, "", fmt.Errorf("caddy %s wrote no result of the connection check", probeProgram)
	}
	return *read.Connected, read.Error, nil
}

// lastLine returns the last line of a text that is not empty.
func lastLine(text []byte) string {
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
