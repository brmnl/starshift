package script

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script reports the sockets that listen on a port of this machine:
// the one on 127.0.0.1 that the test opens, and none on a port without a
// listener. It starts no program besides the shell.
//
// Spec: IMG-034, IMG-036
func TestReadListeners(t *testing.T) {
	scripttest.Require(t)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no listener on 127.0.0.1: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if port < 1024 {
		t.Skipf("the system gave the port %d, below 1024", port)
	}
	local := LocalRunner{Path: toolDir(t, "bash")}
	got, err := ReadListeners(t.Context(), local, port)
	if err != nil || !slices.Equal(got, []netip.Addr{netip.MustParseAddr("127.0.0.1")}) {
		t.Errorf("ReadListeners with a listener: got %v and %v, want [127.0.0.1]", got, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	if got, err := ReadListeners(t.Context(), local, port); err != nil || len(got) != 0 {
		t.Errorf("ReadListeners without a listener: got %v and %v, want none", got, err)
	}
	for _, port := range []int{0, 1023, 65536} {
		var invalid *ValueError
		if _, err := ReadListeners(t.Context(), local, port); !errors.As(err, &invalid) {
			t.Errorf("ReadListeners of the port %d: got %v, want a *ValueError", port, err)
		}
	}
}

func TestReadListeners_Answers(t *testing.T) {
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
		found  []netip.Addr
	}{
		{name: "none", status: 0, stdout: "starshift listeners 0\n"},
		{name: "loopback", status: 0, stdout: "starshift listeners 1 0100007F\n", found: []netip.Addr{netip.MustParseAddr("127.0.0.1")}},
		{
			name: "wildcard_and_ipv6", status: 0, stdout: "starshift listeners 3 00000000 00000000000000000000000000000000 00000000000000000000000001000000\n",
			found: []netip.Addr{netip.MustParseAddr("0.0.0.0"), netip.MustParseAddr("::"), netip.MustParseAddr("::1")},
		},
		{name: "another_address", status: 0, stdout: "starshift listeners 1 0A00000A\n", found: []netip.Addr{netip.MustParseAddr("10.0.0.10")}},
		{name: "a_count_that_differs", status: 0, stdout: "starshift listeners 2 0100007F\n", want: "failed shell"},
		{name: "an_address_that_is_none", status: 0, stdout: "starshift listeners 1 0100007G\n", want: "failed shell"},
		{name: "an_address_of_another_length", status: 0, stdout: "starshift listeners 1 0100007F00\n", want: "failed shell"},
		{name: "failed", status: 84, stdout: "starshift failed listeners\n", want: "failed listeners"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "a_second_line", status: 0, stdout: "starshift listeners 0\nmore\n", want: "failed shell"},
		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, err := ReadListeners(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}}, 15050)
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) || !slices.Equal(found, tt.found) {
				t.Errorf("ReadListeners: got %v and %q, want %v and %q", found, got, tt.found, tt.want)
			}
		})
	}
	if _, err := ReadListeners(t.Context(), probeRunner{err: context.DeadlineExceeded}, 15050); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ReadListeners of a script that did not end: got %v, want the error of the runner", err)
	}
	if ServerListeners().Name() != "server-listeners" || !slices.Contains(Scripts(), ServerListeners()) {
		t.Errorf("Scripts: got no script server-listeners, want one")
	}
}
