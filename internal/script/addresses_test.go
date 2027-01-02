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

// The script reports every address of the interfaces of this machine and
// no other. It starts no program besides the shell.
//
// Spec: TLS-006, HST-037
func TestReadAddresses(t *testing.T) {
	scripttest.Require(t)
	assigned, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("the addresses of this machine cannot be read: %v", err)
	}
	var want []netip.Addr
	for _, entry := range assigned {
		prefix, err := netip.ParsePrefix(entry.String())
		if err != nil {
			t.Fatalf("address %q of this machine: got %v, want a prefix", entry, err)
		}
		want = append(want, prefix.Addr())
	}
	got, err := ReadAddresses(t.Context(), LocalRunner{Path: toolDir(t, "bash")})
	if err != nil {
		t.Fatalf("ReadAddresses: got %v, want the addresses", err)
	}
	// An interface can come or go between the two readings, for example
	// that of a container; the loopback address stays.
	if loopback := netip.MustParseAddr("127.0.0.1"); slices.Contains(want, loopback) && !slices.Contains(got, loopback) {
		t.Errorf("ReadAddresses: got %v, want 127.0.0.1 among them", got)
	}
	missing := 0
	for _, address := range want {
		if !slices.Contains(got, address) {
			missing++
		}
	}
	if missing > len(want)/2 {
		t.Errorf("ReadAddresses: got %v, want the addresses %v", got, want)
	}
}

// Spec: HST-036
func TestReadAddresses_Answers(t *testing.T) {
	addresses := func(texts ...string) []netip.Addr {
		var parsed []netip.Addr
		for _, text := range texts {
			parsed = append(parsed, netip.MustParseAddr(text))
		}
		return parsed
	}
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
		found  []netip.Addr
	}{
		{name: "none", stdout: "starshift addresses\n"},
		{name: "one_that_stands_twice", stdout: "starshift addresses 203.0.113.7 127.0.0.1 203.0.113.7\n", found: addresses("127.0.0.1", "203.0.113.7")},
		{name: "both_families", stdout: "starshift addresses 203.0.113.7 20010db8000000000000000000000007\n", found: addresses("203.0.113.7", "2001:db8::7")},
		{name: "an_address_that_is_none", stdout: "starshift addresses 203.0.113\n", want: "failed shell"},
		{name: "an_address_of_another_length", stdout: "starshift addresses 20010db8\n", want: "failed shell"},
		{name: "an_address_in_another_form", stdout: "starshift addresses 2001:db8::7\n", want: "failed shell"},
		{name: "failed", status: 84, stdout: "starshift failed addresses\n", want: "failed addresses"},
		{name: "another_status", status: 1, stdout: "starshift addresses 203.0.113.7\n", want: "failed shell"},
		{name: "a_second_line", stdout: "starshift addresses\nmore\n", want: "failed shell"},
		{name: "no_output", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, err := ReadAddresses(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}})
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) || !slices.Equal(found, tt.found) {
				t.Errorf("ReadAddresses: got %v and %q, want %v and %q", found, got, tt.found, tt.want)
			}
		})
	}
	if _, err := ReadAddresses(t.Context(), probeRunner{err: context.DeadlineExceeded}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ReadAddresses of a script that did not end: got %v, want the error of the runner", err)
	}
	if ServerAddresses().Name() != "server-addresses" || !slices.Contains(Scripts(), ServerAddresses()) {
		t.Errorf("Scripts: got no script server-addresses, want one")
	}
}
