package lookup

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
)

// answers is a resolver that gives one answer and keeps what it was
// asked.
type answers struct {
	found []netip.Addr
	err   error
	asked []string
	// bounded states that the question had a deadline.
	bounded bool
}

func (a *answers) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	a.asked = append(a.asked, network+" "+host)
	_, a.bounded = ctx.Deadline()
	return slices.Clone(a.found), a.err
}

// A name without a record is told from a resolver that does not answer,
// an IPv4 address has its own form, and the question names the complete
// name, so that no search domain is appended.
//
// Spec: TLS-006
func TestAddresses(t *testing.T) {
	refused := &net.DNSError{Err: "server misbehaving", Name: "shop.example.com", IsTemporary: true}
	tests := []struct {
		name   string
		found  []netip.Addr
		err    error
		want   []netip.Addr
		failed error
	}{
		{
			name:  "both_families",
			found: []netip.Addr{netip.MustParseAddr("2001:db8::7"), netip.MustParseAddr("::ffff:203.0.113.7"), netip.MustParseAddr("2001:db8::7")},
			want:  []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("2001:db8::7")},
		},
		{name: "no_such_name", err: &net.DNSError{Err: "no such host", IsNotFound: true}, failed: ErrNoRecord},
		{name: "no_record", failed: ErrNoRecord},
		{name: "no_answer", err: refused, failed: refused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked := &answers{found: tt.found, err: tt.err}
			got, err := addresses(t.Context(), asked, "shop.example.com")
			if !errors.Is(err, tt.failed) || !slices.Equal(got, tt.want) {
				t.Errorf("addresses: got %v and %v, want %v and %v", got, err, tt.want, tt.failed)
			}
			if want := []string{"ip shop.example.com."}; !slices.Equal(asked.asked, want) || !asked.bounded {
				t.Errorf("question: got %q (bounded %t), want %q with a deadline", asked.asked, asked.bounded, want)
			}
		})
	}
	asked := &answers{}
	got, err := addresses(t.Context(), asked, "203.0.113.7")
	if err != nil || !slices.Equal(got, []netip.Addr{netip.MustParseAddr("203.0.113.7")}) || len(asked.asked) != 0 {
		t.Errorf("addresses of an IP address: got %v, %v and the questions %q, want the address and no question", got, err, asked.asked)
	}
}
