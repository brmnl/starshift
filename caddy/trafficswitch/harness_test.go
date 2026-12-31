package trafficswitch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	_ "github.com/caddyserver/caddy/v2/modules/standard"
)

// The tests of this package run Caddy in the test process, with the module,
// the reverse proxy of Caddy and backends on loopback addresses. They follow
// a request from its admission to its complete end, through the code of
// Caddy that the image runs.

const (
	// oldAlias, newAlias and thirdAlias are the upstream aliases of the
	// tests: loopback addresses, each of which is a backend of its own on
	// the same port.
	oldAlias   = "127.0.0.1"
	newAlias   = "127.0.0.2"
	thirdAlias = "127.0.0.3"

	// shop and blog are the applications of the tests, and web their
	// service.
	shop = "shop-production"
	blog = "blog-production"
	web  = "web"

	// patience bounds every wait of a test for something that must happen.
	// It is no measure of speed: the tests run beside other work.
	patience = 30 * time.Second

	// headerAdmitted is the response header in which the gate of the tests
	// states the upstream alias that the request was admitted to.
	headerAdmitted = "X-Admitted"
	// headerHalt marks a request that the gate halts, and headerID names a
	// request for the count of the backends.
	headerHalt = "X-Halt"
	headerID   = "X-Id"
)

// TestMain gives Caddy a directory of its own for its data and registers
// the gate of the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "trafficswitch")
	if err != nil {
		panic(err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			panic(err)
		}
	}()
	for _, name := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		if err := os.Setenv(name, dir); err != nil {
			panic(err)
		}
	}
	caddy.RegisterModule(gate{})
	m.Run()
}

// gate is a handler of the tests that stands between the admission and the
// reverse proxy. It states the upstream alias of the admission in a response
// header, and a test can halt a request in it.
type gate struct{}

// halt is called for every request that passes the gate, when it is set.
var halt atomic.Pointer[func(*http.Request)] //nolint:gochecknoglobals // Caddy creates the gate from the configuration, so a test reaches it through the package only.

func (gate) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.test_gate", New: func() caddy.Module { return new(gate) }}
}

func (gate) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	if replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		if admitted, found := replacer.GetString(Placeholder); found {
			w.Header().Set(headerAdmitted, admitted)
		}
	}
	if f := halt.Load(); f != nil {
		(*f)(r)
	}
	return next.ServeHTTP(w, r)
}

// haltMarked halts the requests that carry the header X-Halt until the
// returned function is called. A value arrives on the channel when a request
// is halted.
func haltMarked(t *testing.T) (entered <-chan struct{}, release func()) {
	t.Helper()
	in := make(chan struct{}, 16)
	out := make(chan struct{})
	f := func(r *http.Request) {
		if r.Header.Get(headerHalt) == "" {
			return
		}
		in <- struct{}{}
		<-out
	}
	halt.Store(&f)
	var once sync.Once
	release = func() { once.Do(func() { close(out) }) }
	t.Cleanup(func() {
		release()
		halt.Store(nil)
	})
	return in, release
}

// backend is an upstream of the tests.
type backend struct {
	alias string

	mu   sync.Mutex
	seen map[string]int

	// began receives a value when a stream, an upload or an upgraded
	// connection began, cancelled when the request of a stream ended before
	// the stream, and closed when an upgraded connection ended.
	began, cancelled, closed chan struct{}
	// finish is closed to let the streams end.
	finish     chan struct{}
	finishOnce sync.Once
}

func (b *backend) end() { b.finishOnce.Do(func() { close(b.finish) }) }

// count returns how often the backend received the request with the
// identifier.
func (b *backend) count(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seen[id]
}

func (b *backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	b.seen[r.Header.Get(headerID)]++
	b.mu.Unlock()
	// The last element of the path selects what the backend does, so that
	// a route with a prefix reaches the same paths.
	switch r.URL.Path[strings.LastIndex(r.URL.Path, "/"):] {
	case "/stream":
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "first "+b.alias+"\n")
		_ = http.NewResponseController(w).Flush()
		b.began <- struct{}{}
		select {
		case <-b.finish:
			_, _ = io.WriteString(w, "last "+b.alias+"\n")
		case <-r.Context().Done():
			b.cancelled <- struct{}{}
		}
	case "/upload":
		b.began <- struct{}{}
		size, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, "%s received %d bytes", b.alias, size)
	case "/upgrade":
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer conn.Close() //nolint:errcheck // The test reads what the client saw.
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = rw.Flush()
		b.began <- struct{}{}
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				b.closed <- struct{}{}
				return
			}
			_, _ = rw.WriteString(b.alias + " " + line)
			_ = rw.Flush()
		}
	default:
		_, _ = io.WriteString(w, b.alias)
	}
}

// startBackends starts one backend for each alias, all on one port, and
// returns them by alias with the port.
func startBackends(t *testing.T, aliases ...string) (map[string]*backend, int) {
	t.Helper()
	var config net.ListenConfig
	for range 20 {
		first, err := config.Listen(t.Context(), "tcp", net.JoinHostPort(aliases[0], "0"))
		if err != nil {
			t.Fatal(err)
		}
		port := first.Addr().(*net.TCPAddr).Port
		listeners := []net.Listener{first}
		// The port must be free on every address of the tests, also on those
		// without a backend: nothing may answer there.
		for _, alias := range []string{oldAlias, newAlias, thirdAlias} {
			if alias == aliases[0] {
				continue
			}
			l, err := config.Listen(t.Context(), "tcp", net.JoinHostPort(alias, strconv.Itoa(port)))
			if err != nil {
				break
			}
			listeners = append(listeners, l)
		}
		if len(listeners) < 3 {
			for _, l := range listeners {
				_ = l.Close()
			}
			continue
		}
		backends := map[string]*backend{}
		for _, l := range listeners {
			alias := l.Addr().(*net.TCPAddr).IP.String()
			if !slices.Contains(aliases, alias) {
				// No backend on this address: connections are refused.
				_ = l.Close()
				continue
			}
			b := &backend{
				alias: alias, seen: map[string]int{},
				began: make(chan struct{}, 16), cancelled: make(chan struct{}, 16), closed: make(chan struct{}, 16),
				finish: make(chan struct{}),
			}
			backends[alias] = b
			server := &http.Server{Handler: b, ReadHeaderTimeout: patience}
			served := make(chan struct{})
			go func() {
				defer close(served)
				_ = server.Serve(l)
			}()
			t.Cleanup(func() {
				b.end()
				_ = server.Close()
				<-served
			})
		}
		return backends, port
	}
	t.Fatal("no port that is free on every loopback address of the tests")
	return nil, 0
}

// freePort returns a port of the loopback address that was free a moment
// ago.
func freePort(t *testing.T) int {
	t.Helper()
	var config net.ListenConfig
	l, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // The listener only reserved a port.
	return l.Addr().(*net.TCPAddr).Port
}

// served is one route of a configuration of the tests: the requests whose
// path begins with the prefix go to the service.
type served struct {
	prefix       string
	app, service string
}

// layout is what a configuration of the tests holds besides the route
// /other, which a static handler answers.
type layout struct {
	// routes are the routes with the handler of the module. Without a
	// prefix a route takes every request that no earlier route took.
	routes []served
	// second adds the static route /second, so that a reload is
	// observable.
	second bool
	// line and directory replace the line of the module and the directory
	// of the proxy in every handler, when they are set.
	line      int
	directory string
}

// proxy is a Caddy that runs in the test process.
type proxy struct {
	t *testing.T
	// url and admin are the addresses of the server and of the
	// administration endpoint.
	url, admin string
	// directory is the directory of the pointer files.
	directory   string
	backendPort int
	// tryDuration is the time for which the reverse proxy tries a request
	// again, and streamCloseDelay the delay after which the reverse proxy
	// closes the upgraded connections of a configuration that is no longer
	// in use. Each is left out of the configuration when it is zero.
	tryDuration, streamCloseDelay time.Duration
	client                        *http.Client
	running                       bool
}

// newProxy prepares a Caddy whose routes forward to the backends on the
// given port. Nothing runs until a configuration is loaded.
func newProxy(t *testing.T, backendPort int) *proxy {
	t.Helper()
	p := &proxy{
		t:           t,
		url:         fmt.Sprintf("http://127.0.0.1:%d", freePort(t)),
		admin:       fmt.Sprintf("http://127.0.0.1:%d", freePort(t)),
		directory:   t.TempDir(),
		backendPort: backendPort,
		client:      &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
	}
	t.Cleanup(p.stop)
	return p
}

// one is the layout with one route, which sends every request to the
// service web of the application shop.
func one() layout {
	return layout{routes: []served{{app: shop, service: web}}}
}

// config returns the configuration of Caddy for the layout.
func (p *proxy) config(l layout) []byte {
	p.t.Helper()
	static := func(path string) map[string]any {
		return map[string]any{
			"match":  []any{map[string]any{"path": []string{path}}},
			"handle": []any{map[string]any{"handler": "static_response", "body": strings.TrimPrefix(path, "/")}},
		}
	}
	routes := []any{static("/other")}
	if l.second {
		routes = append(routes, static("/second"))
	}
	line, directory := Line, p.directory
	if l.line != 0 {
		line = l.line
	}
	if l.directory != "" {
		directory = l.directory
	}
	for _, r := range l.routes {
		forward := map[string]any{
			"handler":   "reverse_proxy",
			"upstreams": []any{map[string]any{"dial": fmt.Sprintf("{%s}:%d", Placeholder, p.backendPort)}},
		}
		if p.tryDuration > 0 {
			forward["load_balancing"] = map[string]any{"try_duration": p.tryDuration.String(), "try_interval": "20ms"}
		}
		if p.streamCloseDelay > 0 {
			forward["stream_close_delay"] = p.streamCloseDelay.String()
		}
		route := map[string]any{"handle": []any{
			map[string]any{"handler": "starshift", "line": line, "directory": directory, "app": r.app, "service": r.service},
			map[string]any{"handler": "test_gate"},
			forward,
		}}
		if r.prefix != "" {
			route["match"] = []any{map[string]any{"path": []string{r.prefix + "*"}}}
		}
		routes = append(routes, route)
	}
	server := map[string]any{"servers": map[string]any{"test": map[string]any{
		"listen":          []string{strings.TrimPrefix(p.url, "http://")},
		"automatic_https": map[string]any{"disable": true},
		"routes":          routes,
	}}}
	content, err := json.Marshal(map[string]any{
		"admin":   map[string]any{"listen": strings.TrimPrefix(p.admin, "http://"), "config": map[string]any{"persist": false}},
		"logging": map[string]any{"logs": map[string]any{"default": map[string]any{"level": "FATAL"}}},
		"storage": map[string]any{"module": "file_system", "root": filepath.Join(p.t.TempDir(), "storage")},
		"apps":    map[string]any{"http": server},
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return content
}

// run loads the configuration of the layout and waits until the server
// answers. It is the start of Caddy, or a reload when Caddy runs.
func (p *proxy) run(l layout) {
	p.t.Helper()
	if err := p.load(l); err != nil {
		p.t.Fatalf("load the configuration: %v", err)
	}
	path := "/other"
	if l.second {
		path = "/second"
	}
	p.await(path, path[1:])
}

// load loads the configuration of the layout and returns the error of Caddy.
func (p *proxy) load(l layout) error {
	p.t.Helper()
	p.running = true
	return caddy.Load(p.config(l), true)
}

// stop stops Caddy and checks that the table of the module becomes empty: no
// place was taken and not given up. A stop does not wait for the requests in
// progress, whose services leave the table when they have ended.
func (p *proxy) stop() {
	if !p.running {
		return
	}
	p.running = false
	if err := caddy.Stop(); err != nil {
		p.t.Errorf("stop: %v", err)
	}
	for deadline := time.Now().Add(patience); ; {
		owner, entries := snapshot()
		if owner == nil && len(entries) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, found := range entries {
				p.t.Errorf("service %s left in the table %s after the stop", found.file.Name(), patience)
			}
			if len(entries) == 0 {
				p.t.Errorf("instance left in the table %s after the stop", patience)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// await waits until the path is answered with status 200 and the body.
func (p *proxy) await(path, body string) {
	p.t.Helper()
	for deadline := time.Now().Add(patience); ; {
		got, err := p.get(p.t.Context(), path, "")
		if err == nil && got.status == http.StatusOK && got.body == body {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("%s was not answered with status 200 and %q within %s: got %+v, error %v", path, body, patience, got, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// result is the outcome of a request.
type result struct {
	status int
	body   string
	// admitted is the upstream alias that the request was admitted to, as
	// the gate stated it.
	admitted string
	err      error
	took     time.Duration
}

// get requests a path of the server with the given identifier.
func (p *proxy) get(ctx context.Context, path, id string, headers ...string) (result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+path, http.NoBody)
	if err != nil {
		return result{}, err
	}
	return p.do(req, id, headers...)
}

// do sends a request to the server.
func (p *proxy) do(req *http.Request, id string, headers ...string) (result, error) {
	req.Header.Set(headerID, id)
	for _, name := range headers {
		req.Header.Set(name, "1")
	}
	began := time.Now()
	resp, err := p.client.Do(req)
	if err != nil {
		return result{err: err, took: time.Since(began)}, err
	}
	body, err := io.ReadAll(resp.Body)
	err = errors.Join(err, resp.Body.Close())
	return result{status: resp.StatusCode, body: string(body), admitted: resp.Header.Get(headerAdmitted), err: err, took: time.Since(began)}, err
}

// serves checks that a request for the path is answered by the backend with
// the alias, to which it was admitted.
func (p *proxy) serves(path, alias string) {
	p.t.Helper()
	got, err := p.get(p.t.Context(), path, "")
	if err != nil || got.status != http.StatusOK || got.body != alias || got.admitted != alias {
		p.t.Errorf("request for %s: got %+v and error %v, want the answer of %s", path, got, err, alias)
	}
}

// background sends a request beside the test.
func (p *proxy) background(ctx context.Context, path, id string, headers ...string) <-chan result {
	done := make(chan result, 1)
	go func() {
		got, _ := p.get(ctx, path, id, headers...)
		done <- got
	}()
	return done
}

// call sends a request to the administration endpoint and returns the status
// and the body.
func (p *proxy) call(method, path string, body io.Reader) (int, http.Header, []byte) {
	p.t.Helper()
	var last error
	// A reload of the configuration replaces the server of the
	// administration endpoint, so a request without a body is sent again
	// for a short time when no connection is made.
	for range 100 {
		req, err := http.NewRequestWithContext(p.t.Context(), method, p.admin+path, body)
		if err != nil {
			p.t.Fatal(err)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			if body != nil {
				p.t.Fatalf("%s %s: %v", method, path, err)
			}
			last = err
			time.Sleep(20 * time.Millisecond)
			continue
		}
		content, err := io.ReadAll(resp.Body)
		if err = errors.Join(err, resp.Body.Close()); err != nil {
			p.t.Fatal(err)
		}
		return resp.StatusCode, resp.Header, content
	}
	p.t.Fatalf("%s %s: %v", method, path, last)
	return 0, nil, nil
}

// decode reads an answer of the module into the value. Members that the
// value does not know are an error.
func decode(t *testing.T, content []byte, into any) {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(content)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		t.Fatalf("answer of the module: %v in %s", err, content)
	}
}

// query returns the query of a request for a service.
func query(app, service string, more ...string) string {
	values := url.Values{parameterApp: {app}, parameterService: {service}}
	for i := 0; i+1 < len(more); i += 2 {
		values.Set(more[i], more[i+1])
	}
	return "?" + values.Encode()
}

// loadOf asks the module to load the pointer file of a service, which must
// succeed.
func (p *proxy) loadOf(app, service string) loadAnswer {
	p.t.Helper()
	status, _, content := p.call(http.MethodPost, pathLoad+query(app, service), nil)
	if status != http.StatusOK {
		p.t.Fatalf("load of %s/%s: got status %d and %s, want 200", app, service, status, content)
	}
	var answer loadAnswer
	decode(p.t, content, &answer)
	if answer.Module != thisModule() || answer.App != app || answer.Service != service {
		p.t.Errorf("load of %s/%s: got %+v, want the module and the names of the request", app, service, answer)
	}
	return answer
}

// loadFails asks the module to load the pointer file of the service web of
// the application shop, which must fail with the status and the code.
func (p *proxy) loadFails(status int, code string) {
	p.t.Helper()
	const app, service = shop, web
	got, _, content := p.call(http.MethodPost, pathLoad+query(app, service), nil)
	var answer errorAnswer
	decode(p.t, content, &answer)
	if got != status || answer.Error.Code != code || answer.Module != thisModule() {
		p.t.Errorf("load of %s/%s: got status %d and %+v, want status %d and the code %s", app, service, got, answer, status, code)
	}
}

// writePointer replaces the pointer file of a service as starshift does: a
// file is written beside it and renamed over it.
func (p *proxy) writePointer(app, service, content string) {
	p.t.Helper()
	dir := filepath.Join(p.directory, app)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, service+".new"), []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, service+".new"), filepath.Join(dir, service)); err != nil {
		p.t.Fatal(err)
	}
}

// switchOf is the traffic switch as starshift makes it: the replacement of
// the pointer file, the request "load", and the check of its answer.
func (p *proxy) switchOf(app, service, alias string) loadAnswer {
	p.t.Helper()
	p.writePointer(app, service, alias+"\n")
	answer := p.loadOf(app, service)
	if answer.Current.Upstream != alias {
		p.t.Fatalf("current target after the load: got %+v, want the upstream %s", answer.Current, alias)
	}
	return answer
}

// switchTo is the traffic switch of the service web of the application shop.
func (p *proxy) switchTo(alias string) loadAnswer {
	p.t.Helper()
	return p.switchOf(shop, web, alias)
}

// state returns the state of the module.
func (p *proxy) state() stateAnswer {
	p.t.Helper()
	status, _, content := p.call(http.MethodGet, pathState, nil)
	if status != http.StatusOK {
		p.t.Fatalf("state: got status %d and %s, want 200", status, content)
	}
	var answer stateAnswer
	decode(p.t, content, &answer)
	return answer
}

// stateOf returns the state of the service web of an application, or nil
// when the service is not in the table.
func (p *proxy) stateOf(app string) *serviceInfo {
	p.t.Helper()
	for _, found := range p.state().Services {
		if found.App == app && found.Service == web {
			return &found
		}
	}
	return nil
}

// current returns the current target of the service web of the application
// shop, which must have one.
func (p *proxy) current() targetInfo {
	p.t.Helper()
	found := p.stateOf(shop)
	if found == nil || found.Current == nil {
		p.t.Fatalf("state of %s/%s: got %+v, want a current target", shop, web, found)
	}
	return *found.Current
}

// idleOf asks whether a target of the service web of an application is
// idle, and waits for it for the given time.
func (p *proxy) idleOf(app, target string, wait time.Duration) idleAnswer {
	p.t.Helper()
	const service = web
	status, _, content := p.call(http.MethodGet, pathIdle+query(app, service, parameterTarget, target, parameterWait, wait.String()), nil)
	if status != http.StatusOK {
		p.t.Fatalf("idle of %s: got status %d and %s, want 200", target, status, content)
	}
	var answer idleAnswer
	decode(p.t, content, &answer)
	if answer.Module != thisModule() || answer.App != app || answer.Service != service || answer.Target != target {
		p.t.Errorf("idle of %s: got %+v, want the module, the names and the target of the request", target, answer)
	}
	return answer
}

// held checks that a target of the service web of the application shop is
// not idle and has one lease, now and after a wait.
func (p *proxy) held(target string) {
	p.t.Helper()
	const leases = 1
	if got := p.idleOf(shop, target, 0); got.Idle || !got.Known || got.Leases != leases {
		p.t.Errorf("idle of %s: got %+v, want not idle with %d leases", target, got, leases)
	}
	const wait = 200 * time.Millisecond
	began := time.Now()
	got := p.idleOf(shop, target, wait)
	if got.Idle || !got.Known || got.Leases != leases {
		p.t.Errorf("idle of %s after a wait: got %+v, want not idle with %d leases", target, got, leases)
	}
	if waited := time.Since(began); !got.Current && waited < wait {
		p.t.Errorf("the wait for idle of %s returned after %s, want %s or more", target, waited, wait)
	}
}

// freed checks that a target of the service web of the application shop
// becomes idle. The question is repeated as starshift repeats it: one wait
// lasts at most MaxWait.
func (p *proxy) freed(target string) {
	p.t.Helper()
	for deadline := time.Now().Add(patience); ; {
		got := p.idleOf(shop, target, MaxWait)
		if got.Idle && got.Leases == 0 && !got.Current {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("idle of %s: got %+v after %s, want idle", target, got, patience)
		}
	}
}

// receive waits for a value on the channel.
func receive[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-c:
		return value
	case <-time.After(patience):
		t.Fatalf("%s: nothing within %s", what, patience)
		panic("unreachable")
	}
}

// stream begins a streamed response of the backend with the old alias and
// returns after its first line. The returned function reads the rest.
func (p *proxy) stream(ctx context.Context) func() (string, error) {
	p.t.Helper()
	const alias = oldAlias
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+"/stream", http.NoBody)
	if err != nil {
		p.t.Fatal(err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = resp.Body.Close() })
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if want := "first " + alias + "\n"; err != nil || first != want {
		p.t.Fatalf("first line of the stream: got %q and error %v, want %q", first, err, want)
	}
	return func() (string, error) {
		rest, err := io.ReadAll(reader)
		return string(rest), err
	}
}

// upgraded is an upgraded connection through the proxy to a backend, which
// answers every line with its alias and the line.
type upgraded struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
	alias  string
}

// upgrade opens an upgraded connection to the backend, through the route
// that takes every request.
func (p *proxy) upgrade(b *backend) *upgraded {
	p.t.Helper()
	return p.upgradeAt("/upgrade", b)
}

// upgradeAt opens an upgraded connection to the backend by a request for the
// path.
func (p *proxy) upgradeAt(path string, b *backend) *upgraded {
	p.t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(p.t.Context(), "tcp", strings.TrimPrefix(p.url, "http://"))
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(4 * patience)); err != nil {
		p.t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: test\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n"); err != nil {
		p.t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	// The answer to an upgrade has no body.
	if err := resp.Body.Close(); err != nil {
		p.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		p.t.Fatalf("upgrade: got status %d, want 101", resp.StatusCode)
	}
	receive(p.t, b.began, "the upgraded connection at the backend")
	return &upgraded{t: p.t, conn: conn, reader: reader, alias: b.alias}
}

// echo sends a line and checks the answer of the backend.
func (u *upgraded) echo(line string) {
	u.t.Helper()
	if _, err := io.WriteString(u.conn, line+"\n"); err != nil {
		u.t.Fatal(err)
	}
	got, err := u.reader.ReadString('\n')
	if want := u.alias + " " + line + "\n"; err != nil || got != want {
		u.t.Errorf("echo: got %q and error %v, want %q", got, err, want)
	}
}

// close closes the connection as a client that leaves.
func (u *upgraded) close() {
	u.t.Helper()
	if err := u.conn.Close(); err != nil {
		u.t.Fatal(err)
	}
}
