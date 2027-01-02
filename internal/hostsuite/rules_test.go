package hostsuite

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// ofEngine matches a rule or a chain that Docker Engine makes for itself:
// one that names a chain of the engine or a bridge of its networks. A
// table that did not exist before brings its own chains, which accept.
var ofEngine = regexp.MustCompile(` :?(DOCKER[A-Z0-9-]*|docker0|br-[0-9a-f]{12})( |$)| :[A-Z]+ ACCEPT$`)

// compareRules compares two lists of the rules of a server. lost holds the
// rules of before that after does not hold, or holds in another order;
// foreign holds the rules of after that are new and not those of the
// engine.
func compareRules(before, after []string) (lost, foreign []string) {
	next := 0
	for _, rule := range after {
		switch {
		case next < len(before) && rule == before[next]:
			next++
		case !ofEngine.MatchString(rule):
			foreign = append(foreign, rule)
		}
	}
	return before[next:], foreign
}

// A rule that is gone, a rule in another order and a rule that the engine
// does not make are each found, and the rules of the engine are not named.
func TestCompareRules(t *testing.T) {
	const (
		policy  = "iptables-save *filter :FORWARD DROP"
		deny    = "iptables-save *filter -A FORWARD -j ufw-before-forward"
		reject  = "iptables-save *filter -A FORWARD -j ufw-reject-forward"
		chain   = "iptables-save *filter :DOCKER-USER -"
		jump    = "iptables-save *filter -A FORWARD -j DOCKER-USER"
		bridge  = "iptables-save *nat -A POSTROUTING -s 172.18.0.0/16 ! -o br-0123456789ab -j MASQUERADE"
		table   = "iptables-save *nat :PREROUTING ACCEPT"
		another = "iptables-save *filter -A INPUT -p tcp -m tcp --dport 80 -j ACCEPT"
	)
	before := []string{policy, deny, reject}
	tests := []struct {
		name                 string
		after, lost, foreign []string
	}{
		{"unchanged", before, nil, nil},
		{"rules_of_the_engine", []string{policy, chain, jump, deny, reject, table, bridge}, nil, nil},
		{"rule_that_is_gone", []string{policy, deny, chain}, []string{reject}, nil},
		{"policy_that_changed", []string{"iptables-save *filter :FORWARD ACCEPT", deny, reject}, before, []string{deny, reject}},
		{"another_order", []string{policy, reject, deny}, []string{reject}, []string{reject}},
		{"rule_of_another_program", []string{policy, another, deny, reject}, nil, []string{another}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lost, foreign := compareRules(before, tt.after)
			if !slices.Equal(lost, tt.lost) || !slices.Equal(foreign, tt.foreign) {
				t.Errorf("rules: got %q lost and %q foreign, want %q and %q\n%s", lost, foreign, tt.lost, tt.foreign, strings.Join(tt.after, "\n"))
			}
		})
	}
}
