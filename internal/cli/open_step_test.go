package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

// When the limit of --timeout or a signal ends the work between the
// opening of the connections and the start of the read, the one error of
// that end names the step: the connection to the server was open and the
// read had not begun. The sentence on the cause never ends after "while".
//
// Spec: HST-042
// Spec: CLI-009
func TestStopBetweenConnectionAndRead(t *testing.T) {
	const step = "while the connection to the server web1 was open and the read of the server had not begun"
	tests := []struct {
		name string
		read func(ctx context.Context, contacts []*contact)
	}{
		{"lock_status", func(ctx context.Context, contacts []*contact) {
			(&lockReading{}).read(ctx, contacts)
		}},
		{"releases", func(ctx context.Context, contacts []*contact) {
			(&releasesReading{parallel: 1}).read(ctx, contacts)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The limit of the invocation has passed when the read begins.
			ctx, cancel := stop.WithTimeout(t.Context(), time.Nanosecond, "1ns")
			defer cancel()
			<-ctx.Done()
			contacts := []*contact{
				{server: inventory.Server{Name: "web1"}, started: true, connection: &transport.Connection{}},
				{server: inventory.Server{Name: "web2"}, started: true, connection: &transport.Connection{}},
			}
			tt.read(ctx, contacts)
			for _, c := range contacts {
				if !c.stopped || c.err != nil {
					t.Errorf("server %s: got stopped %t and the error %v, want a server that the end of the work stopped", c.server.Name, c.stopped, c.err)
				}
			}
			got := stopErrorOf(ctx, contacts, "one", "several")
			if got == nil {
				t.Fatal("stopErrorOf: got no error, want the error of the limit")
			}
			if !strings.HasSuffix(got.Cause, step) {
				t.Errorf("cause: got %q, want a sentence that ends with %q", got.Cause, step)
			}
			if !strings.Contains(got.Observed, "the work on the servers web1 and web2 was ended") {
				t.Errorf("observed: got %q, want both servers named as ended", got.Observed)
			}
		})
	}
}
