package probe

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// patience bounds every wait of a test for something that must happen.
const patience = 30 * time.Second

// seen is what the server of a test received.
type seen struct {
	method, path, host, header string
}

// newServer starts a server that answers every request with the status of
// the handler and records what it received. A request to /moved is
// answered with a redirect to /target, whose requests are counted.
func newServer(t *testing.T, status int) (address string, got *atomic.Pointer[seen], followed *atomic.Int64) {
	t.Helper()
	got, followed = &atomic.Pointer[seen]{}, &atomic.Int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/target":
			followed.Add(1)
		case "/moved":
			got.Store(&seen{method: r.Method, path: r.URL.RequestURI(), host: r.Host, header: r.Header.Get("X-Probe")})
			http.Redirect(w, r, "/target", http.StatusPermanentRedirect)
			return
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(patience):
			}
			return
		}
		got.Store(&seen{method: r.Method, path: r.URL.RequestURI(), host: r.Host, header: r.Header.Get("X-Probe")})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(strings.Repeat("body ", 1000)))
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://"), got, followed
}

// closedAddress returns an address of the loopback interface on which
// nothing listens.
func closedAddress(t *testing.T) string {
	t.Helper()
	var config net.ListenConfig
	l, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func intOf(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// A probe is one request whose first response is the result: a redirect
// is judged by its own status and never followed, the path, the method
// and the headers are those of the arguments, and the header Host sets
// the host of the request.
//
// Spec: SVC-016, ING-031
func TestRun_Probe(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		request Request
		want    int
		seen    seen
	}{
		{
			"status of the response", http.StatusNoContent,
			Request{Path: "/ready?deep=1", Method: http.MethodGet, Headers: []string{"Host: shop.example.com", "X-Probe: yes"}},
			http.StatusNoContent,
			seen{method: http.MethodGet, path: "/ready?deep=1", host: "shop.example.com", header: "yes"},
		},
		{
			"a redirect is not followed", http.StatusOK,
			Request{Path: "/moved", Method: http.MethodGet, Headers: []string{"Host: shop.example.com"}},
			http.StatusPermanentRedirect,
			seen{method: http.MethodGet, path: "/moved", host: "shop.example.com"},
		},
		{
			"HEAD", http.StatusServiceUnavailable,
			Request{Path: "/", Method: http.MethodHead},
			http.StatusServiceUnavailable,
			seen{method: http.MethodHead, path: "/"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			address, got, followed := newServer(t, tt.status)
			tt.request.Address, tt.request.Timeout = address, patience
			result, err := Run(t.Context(), &tt.request, 1)
			if err != nil || intOf(result.Status) != tt.want || result.Error != "" || result.Connected != nil || result.Line != 1 {
				t.Fatalf("Run: got %+v with the status %d and the error %v, want the status %d", result, intOf(result.Status), err, tt.want)
			}
			received := got.Load()
			if received == nil {
				t.Fatal("server: got no request, want one")
			}
			want := tt.seen
			if want.host == "" {
				want.host = address
			}
			if *received != want {
				t.Errorf("request: got %+v, want %+v", *received, want)
			}
			if followed.Load() != 0 {
				t.Errorf("redirect: got %d requests to its target, want none", followed.Load())
			}
		})
	}
}

// A probe without a response and a connection check report their
// failure as a result, not as an error.
//
// Spec: SVC-016, ING-031
func TestRun_Failures(t *testing.T) {
	t.Parallel()
	address, _, _ := newServer(t, http.StatusOK)
	closed := closedAddress(t)

	refused, err := Run(t.Context(), &Request{Address: closed, Method: http.MethodGet, Path: "/", Timeout: patience}, 1)
	if err != nil || intOf(refused.Status) != 0 || !strings.Contains(refused.Error, "refused") {
		t.Errorf("refused connection: got %+v and the error %v, want the status 0 and the refusal", refused, err)
	}
	start := time.Now()
	slow, err := Run(t.Context(), &Request{Address: address, Method: http.MethodGet, Path: "/slow", Timeout: 300 * time.Millisecond}, 1)
	if err != nil || intOf(slow.Status) != 0 || !strings.Contains(slow.Error, "no response within 300ms") || time.Since(start) > patience/2 {
		t.Errorf("no response in time: got %+v and the error %v after %s, want the status 0 at the limit", slow, err, time.Since(start))
	}
	opened, err := Run(t.Context(), &Request{Address: address, Connect: true, Timeout: patience}, 1)
	if err != nil || opened.Connected == nil || !*opened.Connected || opened.Status != nil || opened.Error != "" {
		t.Errorf("connection check: got %+v and the error %v, want connected", opened, err)
	}
	notOpened, err := Run(t.Context(), &Request{Address: closed, Connect: true, Timeout: patience}, 1)
	if err != nil || notOpened.Connected == nil || *notOpened.Connected || !strings.Contains(notOpened.Error, "refused") {
		t.Errorf("connection check of a closed port: got %+v and the error %v, want not connected with the refusal", notOpened, err)
	}
}

// Arguments that are not accepted send nothing and end with the status 2.
//
// Spec: SVC-016
func TestMain_Arguments(t *testing.T) {
	t.Parallel()
	address, got, _ := newServer(t, http.StatusOK)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no port", []string{"--address", "web"}, "is no host and port"},
		{"no timeout", []string{"--address", address, "--timeout", "0s"}, "--timeout"},
		{"timeout above the limit", []string{"--address", address, "--timeout", "61s"}, "--timeout"},
		{"method", []string{"--address", address, "--method", "POST"}, "neither GET nor HEAD"},
		{"path", []string{"--address", address, "--path", "ready"}, "does not start with /"},
		{"path with a space", []string{"--address", address, "--path", "/a b"}, "white space"},
		{"header", []string{"--address", address, "--header", "no colon"}, "is no header"},
		{"header with a line break", []string{"--address", address, "--header", "X-A: b\r\nX-B: c"}, "is no header"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			set, request := Flags()
			if err := set.Parse(tt.args); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			var out, errOut bytes.Buffer
			if status := Main(t.Context(), request, 1, &out, &errOut); status != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), tt.want) {
				t.Errorf("Main: got the status %d, the output %q and the message %q, want 2, nothing and %q", status, out.String(), errOut.String(), tt.want)
			}
		})
	}
	if got.Load() != nil {
		t.Errorf("server: got a request, want none")
	}
	set, request := Flags()
	if err := set.Parse([]string{"--address", address, "--path", "/moved", "--header", "Host: shop.test", "--header", "X-Probe: 1"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var out, errOut bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if status := Main(ctx, request, 1, &out, &errOut); status != 0 || out.String() != "{\"line\":1,\"status\":308}\n" {
		t.Errorf("Main: got the status %d, the output %q and the message %q, want 0 and the line of the status 308", status, out.String(), errOut.String())
	}
}

// A certificate check reports whether the address presents a certificate
// for the server name that is valid now, and not for another name or
// where the handshake fails.
//
// Spec: TLS-005
func TestRun_Certificate(t *testing.T) {
	t.Parallel()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.StartTLS()
	t.Cleanup(server.Close)
	address := strings.TrimPrefix(server.URL, "https://")
	// The test server of the library presents a certificate for
	// example.com.
	held, err := Run(t.Context(), &Request{Address: address, Certificate: "example.com", Timeout: patience}, 1)
	if err != nil || held.Certificate == nil || !*held.Certificate || held.NotAfter == "" || held.Status != nil {
		t.Errorf("certificate of example.com: got %+v and the error %v, want a valid certificate with its expiry", held, err)
	}
	other, err := Run(t.Context(), &Request{Address: address, Certificate: "shop.example.net", Timeout: patience}, 1)
	if err != nil || other.Certificate == nil || *other.Certificate || !strings.Contains(other.Error, "does not name") {
		t.Errorf("certificate of another name: got %+v and the error %v, want none", other, err)
	}
	closed, err := Run(t.Context(), &Request{Address: closedAddress(t), Certificate: "example.com", Timeout: patience}, 1)
	if err != nil || closed.Certificate == nil || *closed.Certificate || closed.Error == "" {
		t.Errorf("certificate of a closed port: got %+v and the error %v, want none with the reason", closed, err)
	}
}
