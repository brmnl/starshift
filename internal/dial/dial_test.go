package dial

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

// An open port is reported as one, and the other side receives no byte:
// the connection ends at once. A port without a listener refuses.
//
// Spec: TLS-005, SEC-020
func TestOpen(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: got %v, want a listener", err)
	}
	to := netip.MustParseAddrPort(listener.Addr().String())
	received := make(chan []byte, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			close(received)
			return
		}
		defer func() { _ = connection.Close() }()
		_ = connection.SetReadDeadline(time.Now().Add(10 * time.Second))
		content, err := io.ReadAll(connection)
		if err != nil {
			content = []byte(err.Error())
		}
		received <- content
	}()
	if err := Open(t.Context(), to); err != nil {
		t.Errorf("Open: got %v, want a connection", err)
	}
	if content, accepted := <-received; !accepted || len(content) != 0 {
		t.Errorf("received: got %q (accepted: %t), want a connection that ends without a byte", content, accepted)
	}

	ended, end := context.WithCancel(t.Context())
	end()
	if err := Open(ended, to); !errors.Is(err, context.Canceled) {
		t.Errorf("Open after the end of the work: got %v, want its end", err)
	}
	if err := open(t.Context(), to, 0); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("Open at its limit: got %v, want %v", err, ErrNoAnswer)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: got %v, want no error", err)
	}
	if err := Open(t.Context(), to); !errors.Is(err, ErrRefused) {
		t.Errorf("Open of a port without a listener: got %v, want %v", err, ErrRefused)
	}
}
