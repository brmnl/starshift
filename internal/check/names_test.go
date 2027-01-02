package check

import (
	"net/netip"
	"strings"
	"testing"
)

// Records states what does not fit, and a comparison without the
// addresses of the interfaces says so. An AAAA record alone that points
// elsewhere is a mismatch: the finding of the stale record needs an A
// record that points to the server.
//
// Spec: TLS-006
func TestRecords(t *testing.T) {
	parse := func(text string) []netip.Addr {
		var found []netip.Addr
		for word := range strings.FieldsSeq(text) {
			found = append(found, netip.MustParseAddr(word))
		}
		return found
	}
	tests := []struct {
		name, records, addresses string
		incomplete               bool
		id, text                 string
	}{
		{name: "one_record", records: "203.0.113.11", addresses: "203.0.113.11"},
		{name: "both_records", records: "203.0.113.11 2001:db8::1", addresses: "203.0.113.11 2001:db8::1"},
		{name: "the_aaaa_record_alone", records: "2001:db8::1", addresses: "203.0.113.11 2001:db8::1"},
		{name: "a_foreign_a_record", records: "198.51.100.4 2001:db8::1", addresses: "203.0.113.11 2001:db8::1"},
		{name: "a_stale_aaaa_record", records: "203.0.113.11 2001:db8::9", addresses: "203.0.113.11 2001:db8::1", id: TLSStaleAAAA, text: "the default certificate authority validates over IPv6 when an AAAA record exists, and falls back to IPv4 only on a timeout"},
		{name: "a_foreign_aaaa_record_alone", records: "2001:db8::9", addresses: "203.0.113.11", id: TLSMismatch, text: "resolves to 2001:db8::9, and none of these is an address of web1"},
		{name: "without_the_interfaces", records: "198.51.100.4", addresses: "203.0.113.11", incomplete: true, id: TLSMismatch, text: "only its address in the inventory was compared"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Records("web1", "shop.example.com", parse(tt.records), parse(tt.addresses), tt.incomplete)
			switch {
			case got == nil && tt.id != "":
				t.Errorf("Records: got no finding, want %s", tt.id)
			case got != nil && (got.ID != tt.id || got.Result != Warn || got.Blocking() || !strings.Contains(got.Observed, tt.text)):
				t.Errorf("Records: got %+v, want the warning %q with the text %q", *got, tt.id, tt.text)
			}
		})
	}
}
