package trafficswitch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// BenchmarkHandler measures what the handler adds to a request: the
// admission, the value for the reverse proxy and the end of the lease. The
// rest of the route does nothing.
func BenchmarkHandler(b *testing.B) {
	directory := b.TempDir()
	if err := os.Mkdir(filepath.Join(directory, shop), 0o750); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, shop, web), []byte(oldAlias+"\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	h := &Handler{Line: Line, Directory: directory, App: shop, Service: web}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: b.Context()})
	defer cancel()
	if err := h.Provision(ctx); err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := h.Cleanup(); err != nil {
			b.Error(err)
		}
	}()
	next := caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error { return nil })
	request := func() *http.Request {
		r := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/", http.NoBody)
		return r.WithContext(context.WithValue(r.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer()))
	}

	b.Run("one_goroutine", func(b *testing.B) {
		r, w := request(), httptest.NewRecorder()
		b.ReportAllocs()
		for b.Loop() {
			if err := h.ServeHTTP(w, r, next); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("all_processors", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			r, w := request(), httptest.NewRecorder()
			for pb.Next() {
				if err := h.ServeHTTP(w, r, next); err != nil {
					b.Error(err)
					return
				}
			}
		})
	})
}
