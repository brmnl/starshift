package route

import "testing"

// Spec: HST-024
func TestIdentifier(t *testing.T) {
	tests := []struct {
		name string
		hops []Hop
		want string
	}{
		{name: "example_of_the_specification", hops: []Hop{{Host: "bastion.example.com"}, {Host: "10.0.2.15", Port: 2222}}, want: "bastion.example.com_22__10.0.2.15_2222"},
		{name: "ipv6", hops: []Hop{{Host: "2001:db8:10::5", Port: 2200}, {Host: "2001:DB8::20", Port: 2222}}, want: "2001-db8-10--5_2200__2001-db8--20_2222"},
		{name: "ipv6_in_another_spelling", hops: []Hop{{Host: "2001:0db8:10:0:0:0:0:5", Port: 2200}, {Host: "2001:db8:0::20", Port: 2222}}, want: "2001-db8-10--5_2200__2001-db8--20_2222"},
		{name: "case_of_a_name", hops: []Hop{{Host: "Bastion.Example.COM"}, {Host: "DB1"}}, want: "bastion.example.com_22__db1_22"},
		{name: "three_hops", hops: []Hop{{Host: "a"}, {Host: "b", Port: 2022}, {Host: "c"}}, want: "a_22__b_2022__c_22"},
		{name: "host_that_looks_like_a_route", hops: []Hop{{Host: "a"}, {Host: "b_22__c"}}, want: "a_22__b_22__c_22"},
		{name: "character_outside_the_set", hops: []Hop{{Host: "a"}, {Host: "b*c"}}, want: "a_22__b-c_22"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Identifier(tt.hops); got != tt.want {
				t.Errorf("Identifier(%v): got %q, want %q", tt.hops, got, tt.want)
			}
		})
	}
}
