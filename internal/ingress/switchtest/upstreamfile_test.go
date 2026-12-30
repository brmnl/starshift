//go:build integration

package switchtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestUpstreamFile records how the Caddy of the harness treats an upstream
// address that it reads from a file for each request, the mechanism byFile:
// what the adapter makes of such an address, which contents of the file
// lead to the upstream, and where the requests in flight are reported. It
// runs on request, like the measurement.
func TestUpstreamFile(t *testing.T) {
	if os.Getenv(envForm) == "" {
		t.Skipf("the test runs on request: set %s", envForm)
	}
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
	defer stop()
	b := newBench(ctx, t, form{name: "short", mechanism: byFile})
	s := b.server
	alias := b.current
	pointer := filepath.Join(pointerDir, "a")

	d := newDialer(netip.AddrPortFrom(s.address, 443).String(), 0)
	defer d.close()
	c := newClient(row{targetA, http1New}, d, s.roots)
	// get requests the route of A and returns the status of the response.
	get := func(id string) (int, error) {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, http.NoBody)
		if err != nil {
			return 0, err
		}
		req.Header.Set(headerID, id)
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, err
		}
		_, err = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, errors.Join(err, resp.Body.Close())
	}

	t.Run("adapter", func(t *testing.T) {
		placeholder := "{file." + pointerPath("a") + "}"
		text := fmt.Sprintf("http://one.test {\n\treverse_proxy %s\n}\nhttp://two.test {\n\treverse_proxy %s:%d\n}\n", placeholder, placeholder, appPort)
		if err := s.config.WriteFile("adapter.caddy", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := docker(ctx, commandTimeout, "exec", "--", s.ingress,
			"caddy", "adapt", "--config", configDir+"/adapter.caddy", "--adapter", "caddyfile")
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			Apps struct {
				HTTP struct {
					Servers map[string]struct {
						Routes []adminRoute `json:"routes"`
					} `json:"servers"`
				} `json:"http"`
			} `json:"apps"`
		}
		if err := json.Unmarshal([]byte(out), &config); err != nil {
			t.Fatalf("adapted configuration: %v", err)
		}
		var got []string
		for _, srv := range config.Apps.HTTP.Servers {
			for _, route := range srv.Routes {
				got = append(got, dials(route)...)
			}
		}
		slices.Sort(got)
		// Without a port the adapter adds the port 80 (F-320).
		want := []string{placeholder + ":80", fmt.Sprintf("%s:%d", placeholder, appPort)}
		if !slices.Equal(got, want) {
			t.Errorf("dial addresses: got %q, want %q", got, want)
		}
	})

	t.Run("content", func(t *testing.T) {
		tests := []struct {
			name    string
			content string
			missing bool
			want    int
		}{
			{name: "line_feed", content: alias + "\n", want: http.StatusOK},
			{name: "no_line_feed", content: alias, want: http.StatusOK},
			{name: "carriage_return_and_line_feed", content: alias + "\r\n", want: http.StatusOK},
			{name: "two_line_feeds", content: alias + "\n\n", want: http.StatusBadGateway},
			{name: "half_written", content: alias[:len(alias)/2], want: http.StatusBadGateway},
			{name: "empty", content: "", want: http.StatusBadGateway},
			{name: "missing", missing: true, want: http.StatusBadGateway},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				var err error
				if tt.missing {
					err = s.config.Remove(pointer)
				} else {
					err = s.config.WriteFile(pointer, []byte(tt.content), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
				got, err := get("u-" + tt.name)
				if err != nil {
					t.Fatalf("request: %v", err)
				}
				if got != tt.want {
					t.Errorf("status: got %d, want %d", got, tt.want)
				}
			})
		}
		if err := s.config.WriteFile(pointer, []byte(alias+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("in_flight", func(t *testing.T) {
		// A request with a slow response is in flight for seconds.
		id := ""
		for i := 0; slowness(id, slowShortest, slowLongest) == 0; i++ {
			id = fmt.Sprintf("u-slow-%d", i)
		}
		var pending sync.WaitGroup
		var status int
		var failure error
		pending.Go(func() { status, failure = get(id) })
		defer func() {
			pending.Wait()
			if failure != nil || status != http.StatusOK {
				t.Errorf("slow request: got status %d and error %v, want status %d", status, failure, http.StatusOK)
			}
		}()
		// The list of the admin endpoint names the address that the
		// placeholder led to, which the drain reads (F-324).
		var counts map[string]int
		for deadline := time.Now().Add(slowShortest); time.Now().Before(deadline) && counts[upstreamOf(alias)] == 0; {
			var err error
			if counts, err = s.inFlight(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if got := counts[upstreamOf(alias)]; got != 1 {
			t.Errorf("requests in flight for %s: got %d, want 1; the list is %v", upstreamOf(alias), got, counts)
		}
		var listed []string
		for address := range counts {
			listed = append(listed, address)
		}
		slices.Sort(listed)
		t.Logf("addresses in the list of upstreams: %s", strings.Join(listed, ", "))
	})
}

// dials returns the dial addresses below a route of an adapted
// configuration.
func dials(route adminRoute) []string {
	var found []string
	for _, handler := range route.Handle {
		for _, upstream := range handler.Upstreams {
			found = append(found, upstream.Dial)
		}
		for _, nested := range handler.Routes {
			found = append(found, dials(nested)...)
		}
	}
	return found
}
