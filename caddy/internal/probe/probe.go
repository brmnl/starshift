// Package probe holds the readiness probe of the switch module: the
// subcommand "caddy starshift-probe", which starshift runs by exec in the
// ingress container to probe a new container of a service with a route
// (docs/spec/06-ingress.md, ING-031; docs/spec/08-services.md, SVC-016).
//
// A probe is one HTTP request, GET or HEAD, to an address on the ingress
// network, with the path and the request headers that starshift gives and
// a time limit for the whole request. It never follows a redirect: the
// status of the first response is the result, and its body is not read.
// A connection check opens one TCP connection to the address and closes
// it at once. A certificate check makes one TLS handshake with the
// address for a server name and reports whether the certificate that the
// address presents for it is valid at the current time; it trusts no
// root, because it asks only whether a certificate is held
// (docs/spec/07-tls-and-request-handling.md, TLS-005). Neither uses a proxy, a connection that a former request
// left open or anything of the environment of the process.
//
// The result is one line of JSON on the standard output, and the
// subcommand ends with the status 0 whenever the check was made, whatever
// its result. Arguments that the subcommand does not accept end it with
// the status 2 and a message on the standard error, and it sends nothing.
//
//	caddy starshift-probe --address web-a1b2c3:8080 --path /ready --method GET --header "Host: shop.example.com" --timeout 5s
//	{"line":1,"status":308}
//	caddy starshift-probe --address web-a1b2c3:9090 --connect --timeout 5s
//	{"line":1,"connected":true}
//	{"line":1,"status":0,"error":"dial tcp 10.0.3.7:8080: connect: connection refused"}
//	caddy starshift-probe --address 127.0.0.1:443 --certificate shop.example.com --timeout 5s
//	{"line":1,"certificate":true,"not_after":"2027-03-31T12:00:00Z"}
//
// The subcommand belongs to line 1 of the switch module: every image of
// that line holds it.
package probe

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strings"
	"time"
)

// Name is the name of the subcommand.
const Name = "starshift-probe"

// The limits of the arguments.
const (
	// maxTimeout is the longest time limit of a probe. SVC-016 allows
	// 60s; a connection check uses the same limit.
	maxTimeout = 60 * time.Second
	// maxPath is the longest path with its query (SVC-016 allows 1024
	// characters).
	maxPath = 1024
	// maxHeaders is the largest number of request headers.
	maxHeaders = 64
)

// Result is the line that the subcommand writes.
type Result struct {
	// Line is the line of the switch module.
	Line int `json:"line"`
	// Status is the status of the first response of a probe, or zero
	// when no response arrived. It is left out of a connection check.
	Status *int `json:"status,omitempty"`
	// Connected states for a connection check whether the connection was
	// opened. It is left out of a probe.
	Connected *bool `json:"connected,omitempty"`
	// Certificate states for a certificate check whether the address
	// presented a certificate for the server name that is valid now, and
	// NotAfter is its expiry.
	Certificate *bool  `json:"certificate,omitempty"`
	NotAfter    string `json:"not_after,omitempty"`
	// Error states why no response arrived or no connection was opened.
	Error string `json:"error,omitempty"`
}

// Request is what the arguments ask for.
type Request struct {
	// Address is the host and the port, such as "web-a1b2c3:8080".
	Address string
	// Connect makes the request a connection check.
	Connect bool
	// Certificate makes the request a certificate check for this server
	// name.
	Certificate string
	// Method is GET or HEAD, and Path the path with its optional query.
	Method string
	Path   string
	// Headers holds the request headers in their order, each as "Name:
	// value". A header Host sets the host of the request.
	Headers []string
	// Timeout limits the whole check.
	Timeout time.Duration
}

// headers is a flag that can be given several times.
type headers struct{ values *[]string }

func (h headers) String() string {
	if h.values == nil {
		return ""
	}
	return strings.Join(*h.values, ", ")
}

func (h headers) Set(value string) error {
	*h.values = append(*h.values, value)
	return nil
}

// Flags returns the flag set of the subcommand and the request that it
// fills.
func Flags() (*flag.FlagSet, *Request) {
	r := &Request{}
	set := flag.NewFlagSet(Name, flag.ContinueOnError)
	set.StringVar(&r.Address, "address", "", "the host and the port of the container")
	set.BoolVar(&r.Connect, "connect", false, "open a TCP connection only")
	set.StringVar(&r.Certificate, "certificate", "", "check the certificate that the address presents for this server name")
	set.StringVar(&r.Method, "method", http.MethodGet, "GET or HEAD")
	set.StringVar(&r.Path, "path", "/", "the path with its optional query")
	set.Var(headers{values: &r.Headers}, "header", "a request header \"Name: value\"; may be given several times")
	set.DurationVar(&r.Timeout, "timeout", 5*time.Second, "the time limit of the check")
	return set, r
}

// UsageError reports arguments that the subcommand does not accept.
type UsageError struct {
	Problem string
}

// Error states the problem.
func (e *UsageError) Error() string {
	return "starshift-probe: " + e.Problem
}

// check returns the request line parts that the arguments give, or a
// *UsageError.
func (r *Request) check() (host string, header http.Header, err error) {
	if _, port, err := net.SplitHostPort(r.Address); err != nil || port == "" {
		return "", nil, &UsageError{Problem: fmt.Sprintf("--address %q is no host and port", r.Address)}
	}
	if r.Timeout <= 0 || r.Timeout > maxTimeout {
		return "", nil, &UsageError{Problem: fmt.Sprintf("--timeout %s is not above 0s and at most %s", r.Timeout, maxTimeout)}
	}
	if r.Connect || r.Certificate != "" {
		if r.Certificate != "" && (len(r.Certificate) > 253 || strings.ContainsFunc(r.Certificate, func(c rune) bool { return c <= ' ' || c == 0x7f || c == '/' })) {
			return "", nil, &UsageError{Problem: fmt.Sprintf("--certificate %q is no server name", r.Certificate)}
		}
		return "", nil, nil
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "", nil, &UsageError{Problem: fmt.Sprintf("--method %q is neither GET nor HEAD", r.Method)}
	}
	if !strings.HasPrefix(r.Path, "/") || len(r.Path) > maxPath || strings.ContainsFunc(r.Path, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return "", nil, &UsageError{Problem: fmt.Sprintf("--path %q does not start with / or holds white space or a control character", r.Path)}
	}
	if len(r.Headers) > maxHeaders {
		return "", nil, &UsageError{Problem: fmt.Sprintf("more than %d headers", maxHeaders)}
	}
	header = http.Header{}
	for _, entry := range r.Headers {
		name, value, found := strings.Cut(entry, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !found || name == "" || strings.ContainsFunc(name+value, func(c rune) bool { return c < ' ' || c == 0x7f }) || strings.ContainsAny(name, " \t") {
			return "", nil, &UsageError{Problem: fmt.Sprintf("--header %q is no header \"Name: value\"", entry)}
		}
		if strings.EqualFold(name, "Host") {
			host = value
			continue
		}
		header.Add(textproto.CanonicalMIMEHeaderKey(name), value)
	}
	return host, header, nil
}

// Run makes the check that the request asks for and returns its result.
// The error is a *UsageError for arguments that are not accepted; a check
// whose answer is a failure is no error.
func Run(ctx context.Context, r *Request, line int) (Result, error) {
	host, header, err := r.check()
	if err != nil {
		return Result{}, err
	}
	result := Result{Line: line}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	if r.Certificate != "" {
		return certificate(ctx, r, result), nil
	}
	if r.Connect {
		connected := false
		result.Connected = &connected
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "tcp", r.Address)
		if err != nil {
			result.Error = err.Error()
			return result, nil
		}
		connected = true
		if err := conn.Close(); err != nil {
			result.Error = "the connection was opened and its close failed: " + err.Error()
		}
		return result, nil
	}
	status := 0
	result.Status = &status
	request, err := http.NewRequestWithContext(ctx, r.Method, "http://"+r.Address+r.Path, http.NoBody)
	if err != nil {
		return Result{}, &UsageError{Problem: err.Error()}
	}
	request.Header = header
	if host != "" {
		request.Host = host
	}
	request.Close = true
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, ForceAttemptHTTP2: false},
		// The first response is the result: a redirect is never followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		result.Error = err.Error()
		var timeout interface{ Timeout() bool }
		if errors.As(err, &timeout) && timeout.Timeout() {
			result.Error = fmt.Sprintf("no response within %s: %v", r.Timeout, err)
		}
		return result, nil
	}
	status = response.StatusCode
	if err := response.Body.Close(); err != nil {
		result.Error = "the response arrived and its body could not be closed: " + err.Error()
	}
	return result, nil
}

// certificate makes the certificate check of a request.
func certificate(ctx context.Context, r *Request, result Result) Result {
	valid := false
	result.Certificate = &valid
	dialer := tls.Dialer{Config: &tls.Config{
		ServerName: r.Certificate,
		// The check asks whether a certificate is held, not whom it is
		// trusted by: the root of an ACME test server or of the internal
		// authority is in no trust store of the container.
		InsecureSkipVerify: true, //nolint:gosec // The certificate is read, not trusted.
		MinVersion:         tls.VersionTLS12,
	}}
	conn, err := dialer.DialContext(ctx, "tcp", r.Address)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer conn.Close() //nolint:errcheck // The connection was only read.
	state := conn.(*tls.Conn).ConnectionState()
	if len(state.PeerCertificates) == 0 {
		result.Error = "the address presented no certificate"
		return result
	}
	leaf := state.PeerCertificates[0]
	now := time.Now()
	result.NotAfter = leaf.NotAfter.UTC().Format(time.RFC3339)
	switch {
	case now.Before(leaf.NotBefore), now.After(leaf.NotAfter):
		result.Error = "the certificate is not valid at " + now.UTC().Format(time.RFC3339)
	case leaf.VerifyHostname(r.Certificate) != nil:
		result.Error = "the certificate does not name " + r.Certificate
	default:
		valid = true
	}
	return result
}

// Main runs the subcommand with the parsed request and writes the result
// to out, or the problem to errOut. It returns the exit status.
func Main(ctx context.Context, r *Request, line int, out, errOut io.Writer) int {
	result, err := Run(ctx, r, line)
	var usage *UsageError
	if errors.As(err, &usage) {
		_, _ = fmt.Fprintln(errOut, usage.Error())
		return 2
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "starshift-probe: "+err.Error())
		return 1
	}
	if _, err := out.Write(append(encoded, '\n')); err != nil {
		return 1
	}
	return 0
}
