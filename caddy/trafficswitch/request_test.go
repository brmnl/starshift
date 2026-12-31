package trafficswitch

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// start runs a Caddy with one route of the service web of the application
// shop, whose pointer file names the old alias.
func start(t *testing.T, backendPort int) *proxy {
	t.Helper()
	p := newProxy(t, backendPort)
	p.writePointer(shop, web, oldAlias+"\n")
	p.run(one())
	return p
}

// A request is halted between its admission and the reverse proxy while a
// traffic switch is made. It reaches the old container, which is not idle
// until the request has ended.
//
// Spec: ING-030, ING-032, ING-049
func TestRequest_HaltedBetweenAdmissionAndUpstream(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	before := p.current()
	entered, release := haltMarked(t)

	halted := p.background(t.Context(), "/", "halted", headerHalt)
	receive(t, entered, "the halted request")
	answer := p.switchTo(newAlias)
	if answer.Replaced == nil || *answer.Replaced != (targetInfo{ID: before.ID, Upstream: oldAlias, Leases: 1}) {
		t.Fatalf("replaced target: got %+v, want the old target with 1 lease", answer.Replaced)
	}
	if len(answer.Draining) != 1 || answer.Draining[0] != *answer.Replaced {
		t.Errorf("draining targets: got %+v, want the replaced target", answer.Draining)
	}
	if answer.Current.ID == before.ID || answer.Current.Leases != 0 {
		t.Errorf("current target: got %+v, want a new identity without a lease", answer.Current)
	}
	p.held(before.ID)
	p.serves("/", newAlias)
	if got := backends[oldAlias].count("halted"); got != 0 {
		t.Errorf("halted request at the old backend before its release: got %d, want 0", got)
	}

	release()
	if got := receive(t, halted, "the answer to the halted request"); got.err != nil || got.status != http.StatusOK || got.body != oldAlias || got.admitted != oldAlias {
		t.Errorf("halted request: got %+v, want the answer of %s", got, oldAlias)
	}
	if got := backends[newAlias].count("halted"); got != 0 {
		t.Errorf("halted request at the new backend: got %d, want 0", got)
	}
	p.freed(before.ID)
	if got := p.stateOf(shop); got == nil || len(got.Draining) != 0 {
		t.Errorf("state after the request ended: got %+v, want no draining target", got)
	}
}

// The reverse proxy tries a request again and again while a traffic switch
// is made. Every attempt goes to the container of the admission, and the
// request is counted as long as the attempts last.
//
// Spec: ING-023, ING-049
func TestRequest_RetriesStayOnTheTarget(t *testing.T) {
	// Nothing listens on the third alias, so every attempt is refused.
	backends, port := startBackends(t, oldAlias, newAlias)
	const tryFor = 1500 * time.Millisecond
	p := newProxy(t, port)
	p.tryDuration = tryFor
	p.writePointer(shop, web, thirdAlias+"\n")
	p.run(one())
	before := p.current()

	retried := p.background(t.Context(), "/", "retried")
	for deadline := time.Now().Add(patience); p.current().Leases != 1; {
		if time.Now().After(deadline) {
			t.Fatal("the request was not admitted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	answer := p.switchTo(newAlias)
	if answer.Replaced == nil || answer.Replaced.ID != before.ID {
		t.Fatalf("replaced target: got %+v, want the target %s", answer.Replaced, before.ID)
	}
	got := receive(t, retried, "the answer to the retried request")
	if got.err != nil || got.status != http.StatusBadGateway {
		t.Errorf("retried request: got %+v, want status 502", got)
	}
	if got.took < tryFor-100*time.Millisecond {
		t.Errorf("retried request: answered after %s, want about %s of attempts", got.took, tryFor)
	}
	for alias, b := range backends {
		if n := b.count("retried"); n != 0 {
			t.Errorf("retried request at the backend %s: got %d, want 0", alias, n)
		}
	}
	p.freed(before.ID)
	p.serves("/", newAlias)
}

// An upgraded connection is held across a traffic switch. It stays on the
// old container and is counted until it closes.
//
// Spec: ING-032, ING-034, ING-049
func TestRequest_UpgradedConnection(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	before := p.current()

	connection := p.upgrade(backends[oldAlias])
	connection.echo("before the switch")
	p.switchTo(newAlias)
	p.held(before.ID)
	connection.echo("after the switch")
	// A new connection reaches the new container.
	later := p.upgrade(backends[newAlias])
	later.echo("new connection")
	p.held(before.ID)

	connection.close()
	p.freed(before.ID)
	receive(t, backends[oldAlias].closed, "the end of the upgraded connection at the old backend")
	later.echo("after the old connection closed")
	later.close()
	receive(t, backends[newAlias].closed, "the end of the upgraded connection at the new backend")
}

// A streamed response is held across a traffic switch. It is counted until
// its last byte was passed on.
//
// Spec: ING-032, ING-049
func TestRequest_StreamedResponse(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	before := p.current()

	rest := p.stream(t.Context())
	p.switchTo(newAlias)
	p.held(before.ID)
	backends[oldAlias].end()
	if got, err := rest(); err != nil || got != "last "+oldAlias+"\n" {
		t.Errorf("rest of the stream: got %q and error %v, want the last line of %s", got, err, oldAlias)
	}
	p.freed(before.ID)
}

// An upload whose body the ingress still reads at a traffic switch is
// counted from its admission and answered by the old container.
//
// Spec: ING-032, ING-049
func TestRequest_UploadInProgress(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	before := p.current()

	reader, writer := io.Pipe()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, p.url+"/upload", reader)
	if err != nil {
		t.Fatal(err)
	}
	uploaded := make(chan result, 1)
	go func() {
		got, _ := p.do(req, "upload")
		uploaded <- got
	}()
	if _, err := io.WriteString(writer, "first half, "); err != nil {
		t.Fatal(err)
	}
	receive(t, backends[oldAlias].began, "the upload at the old backend")

	p.switchTo(newAlias)
	p.held(before.ID)
	if _, err := io.WriteString(writer, "second half"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%s received %d bytes", oldAlias, len("first half, second half"))
	if got := receive(t, uploaded, "the answer to the upload"); got.err != nil || got.status != http.StatusOK || got.body != want {
		t.Errorf("upload: got %+v, want %q", got, want)
	}
	if got := backends[newAlias].count("upload"); got != 0 {
		t.Errorf("upload at the new backend: got %d, want 0", got)
	}
	p.freed(before.ID)
}

// The count of a request ends when its client has left.
//
// Spec: ING-032, ING-049
func TestRequest_ClientGone(t *testing.T) {
	t.Run("during_the_response", func(t *testing.T) {
		backends, port := startBackends(t, oldAlias, newAlias)
		p := start(t, port)
		before := p.current()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p.stream(ctx)
		p.switchTo(newAlias)
		p.held(before.ID)
		// The backend has not ended the response. The client leaves, and
		// the reverse proxy leaves the route by a panic.
		cancel()
		p.freed(before.ID)
		receive(t, backends[oldAlias].cancelled, "the end of the request at the backend")
		if got := p.stateOf(shop); got == nil || got.Current == nil || got.Current.Leases != 0 || len(got.Draining) != 0 {
			t.Errorf("state after the client went away: got %+v, want no lease", got)
		}
	})

	t.Run("before_the_upstream", func(t *testing.T) {
		backends, port := startBackends(t, oldAlias, newAlias)
		p := start(t, port)
		before := p.current()
		entered, release := haltMarked(t)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		gone := p.background(ctx, "/", "gone", headerHalt)
		receive(t, entered, "the halted request")
		cancel()
		if got := receive(t, gone, "the end of the request at the client"); got.err == nil {
			t.Errorf("request of the client that went away: got %+v, want an error", got)
		}
		p.switchTo(newAlias)
		// The request is still in the route, so it is still counted.
		p.held(before.ID)
		release()
		p.freed(before.ID)
		if got := backends[newAlias].count("gone"); got != 0 {
			t.Errorf("request of the client that went away at the new backend: got %d, want 0", got)
		}
	})
}

// 1,000 requests are admitted from many connections while 100 traffic
// switches are made between two containers. Every request is answered by the
// container that it was admitted to, and after the last request has ended
// the module reports no request for any target.
//
// Spec: ING-049
func TestRequest_ManyAcrossManySwitches(t *testing.T) {
	const (
		clients  = 8
		requests = 1000
		switches = 100
	)
	_, port := startBackends(t, oldAlias, newAlias)
	p := start(t, port)
	shared := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: clients}}
	defer shared.CloseIdleConnections()

	var sent atomic.Int64
	var work sync.WaitGroup
	stop := make(chan struct{})
	for range clients {
		work.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, p.url+"/", http.NoBody)
				if err != nil {
					t.Error(err)
					return
				}
				resp, err := shared.Do(req)
				if err != nil {
					t.Errorf("request: %v", err)
					return
				}
				body, err := io.ReadAll(resp.Body)
				if closeErr := resp.Body.Close(); err != nil || closeErr != nil {
					t.Errorf("response: %v, %v", err, closeErr)
					return
				}
				admitted := resp.Header.Get(headerAdmitted)
				if resp.StatusCode != http.StatusOK || admitted == "" || string(body) != admitted {
					t.Errorf("request: got status %d and the answer of %q, want status 200 and the answer of %q, to which it was admitted",
						resp.StatusCode, body, admitted)
				}
				sent.Add(1)
			}
		})
	}
	targets := []string{p.current().ID}
	for i := range switches {
		alias := newAlias
		if i%2 == 1 {
			alias = oldAlias
		}
		targets = append(targets, p.switchTo(alias).Current.ID)
		// Requests are answered between the switches.
		for until, deadline := sent.Load()+requests/switches, time.Now().Add(patience); sent.Load() < until && !t.Failed(); {
			if time.Now().After(deadline) {
				t.Fatalf("no %d requests were answered within %s", requests/switches, patience)
			}
			time.Sleep(time.Millisecond)
		}
	}
	close(stop)
	work.Wait()

	if got := sent.Load(); got < requests && !t.Failed() {
		t.Errorf("requests answered: got %d, want %d or more", got, requests)
	}
	state := p.stateOf(shop)
	if state == nil || state.Current == nil || state.Current.Leases != 0 || len(state.Draining) != 0 {
		t.Fatalf("state after the last request: got %+v, want no lease and no draining target", state)
	}
	for _, target := range targets[:len(targets)-1] {
		if got := p.idleOf(shop, target, 0); !got.Idle || got.Leases != 0 {
			t.Errorf("idle of the former target %s: got %+v, want idle", target, got)
		}
	}
}

// The module reads nothing from a disk for a request: the requests are
// answered after the directory of the pointer files was removed.
//
// Spec: ING-049
func TestRequest_ReadsNoFile(t *testing.T) {
	_, port := startBackends(t, oldAlias)
	p := start(t, port)
	before := p.current()
	if err := os.RemoveAll(p.directory); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		p.serves("/", oldAlias)
	}
	if got := p.current(); got != before {
		t.Errorf("current target after the requests: got %+v, want %+v", got, before)
	}
	if got := p.stateOf(shop); got.Fault != nil {
		t.Errorf("fault after the requests: got %+v, want none, because nothing was read", got.Fault)
	}
}

// The paths of the module are served on the administration endpoint only. On
// the listener of the routes they are paths of a route as any other.
//
// Spec: ING-009
func TestRequest_ModulePathsAreNoPartOfARoute(t *testing.T) {
	_, port := startBackends(t, oldAlias)
	p := start(t, port)
	for _, path := range []string{pathState, pathLoad + query(shop, web), pathIdle + query(shop, web)} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			req, err := http.NewRequestWithContext(t.Context(), method, p.url+path, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.do(req, "")
			if err != nil || got.body != oldAlias || strings.Contains(got.body, "module") {
				t.Errorf("%s %s on the listener of the routes: got %+v and error %v, want the answer of the backend", method, path, got, err)
			}
		}
	}
	if got := p.current(); got.Upstream != oldAlias || got.Leases != 0 {
		t.Errorf("current target: got %+v, want %s without a lease", got, oldAlias)
	}
}
