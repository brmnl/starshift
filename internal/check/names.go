package check

import (
	"net/netip"
	"slices"
	"strings"
)

// The identifiers of the findings of the routes and their host names
// (docs/spec/07-tls-and-request-handling.md, TLS-032).
const (
	TLSNoRecord       = "tls.dns_no_record"
	TLSUnresolved     = "tls.dns_unresolved"
	TLSMismatch       = "tls.dns_mismatch"
	TLSStaleAAAA      = "tls.dns_stale_aaaa"
	TLSChallengePorts = "tls.challenge_ports"
	TLSPlainHTTP      = "tls.plain_http"
	TLSHostSetting    = "tls.host_setting_conflict"
)

// expectedRecords is what the checks of a host name need.
const expectedRecords = "an A or an AAAA record that points to the server, and none of the other family that points elsewhere"

// NoRecord returns the warning for a host name of the mode auto that has
// neither an A nor an AAAA record (TLS-006).
func NoRecord(server, host string) Finding {
	return warn(TLSNoRecord, server,
		"the name "+host+" has neither an A nor an AAAA record, so no certificate can be issued for it until it has one that points to "+server,
		expectedRecords, "create an A or an AAAA record for "+host+"; the ingress then obtains the certificate without a further command")
}

// Unresolved returns the warning for a host name of the mode auto whose
// records could not be compared with the addresses of a server, because
// the resolver of the operator machine gave no answer about the name, or
// because no address of the server is known (TLS-006).
func Unresolved(server, host string, cause error) Finding {
	return warn(TLSUnresolved, server,
		"the records of "+host+" could not be compared with the addresses of "+server+" from this machine: "+cause.Error(),
		expectedRecords, "check the name resolution of this machine, or the records of "+host+" from another one")
}

// Records compares the addresses that a host name of the mode auto
// resolves to with the addresses of a server (TLS-006): the one of the
// inventory and those of its interfaces. incomplete states that the
// server did not state the addresses of its interfaces. It returns nil
// where the records fit. The finding is a warning and never blocks: a
// server can be behind address translation or another proxy, where the
// comparison does not apply.
func Records(server, host string, records, addresses []netip.Addr, incomplete bool) *Finding {
	var own, stale []string
	for _, record := range records {
		switch {
		case slices.Contains(addresses, record):
			own = append(own, record.String())
		case record.Is6():
			stale = append(stale, record.String())
		}
	}
	remedy := "correct the records of " + host + ", unless another machine passes its requests on to " + server
	if len(own) == 0 {
		all := make([]string, 0, len(records))
		for _, record := range records {
			all = append(all, record.String())
		}
		note := ""
		if incomplete {
			note = "; the addresses of its interfaces could not be read, and only its address in the inventory was compared"
		}
		f := warn(TLSMismatch, server, "the name "+host+" resolves to "+strings.Join(all, ", ")+", and none of these is an address of "+server+note, expectedRecords, remedy)
		return &f
	}
	// The A record that points to the server stands among its own.
	pointed := slices.ContainsFunc(records, func(record netip.Addr) bool { return record.Is4() && slices.Contains(addresses, record) })
	if !pointed || len(stale) == 0 {
		return nil
	}
	own = slices.DeleteFunc(own, func(text string) bool { return strings.Contains(text, ":") })
	f := warn(TLSStaleAAAA, server,
		"the A record of "+host+", "+strings.Join(own, ", ")+", points to "+server+", and its AAAA record, "+strings.Join(stale, ", ")+
			", to an address that is not one of the server's: the default certificate authority validates over IPv6 when an AAAA record exists, and falls back to IPv4 only on a timeout",
		expectedRecords, remedy)
	return &f
}

// ChallengePorts returns the warning for an ingress that does not publish
// the ports 80 and 443 on a public address, on a server with host names
// of the mode auto for which it holds no certificate (TLS-006). reason
// states the setting.
func ChallengePorts(server string, hosts []string, reason string) Finding {
	return warn(TLSChallengePorts, server,
		"the ingress of "+server+" does not publish the ports 80 and 443 on a public address ("+reason+"), and a certificate for "+strings.Join(hosts, ", ")+
			" needs one of them: port 80 or 443 of the public address must be forwarded to the ingress",
		"port 80 or 443 of the public address reaches the ingress", "forward port 80 or 443 of the public address to the ingress")
}

// PlainHTTP returns the warning for a route without TLS on a server whose
// ingress can be reached directly (TLS-013).
func PlainHTTP(server, service, route string) Finding {
	f := warn(TLSPlainHTTP, server,
		"the route of "+service+" for "+route+" has tls: \"off\", and the ingress of "+server+" can be reached directly: requests and answers pass unencrypted",
		"a route with TLS, or an ingress that is published on private addresses only or not at all",
		"remove tls: \"off\" from the route, or publish the ingress behind a proxy that terminates TLS with ingress.publish or ingress.bind")
	f.Service = service
	return f
}

// HostSettingConflict returns the finding for a setting of a host name to
// which the routes of a service of the run give another value than the
// routes that a service outside the run keeps (TLS-002).
func HostSettingConflict(server, host, setting, service, other string) Finding {
	return Finding{
		ID: TLSHostSetting, Result: Fail, Server: server,
		Observed:    "the routes of " + service + " give the host name " + host + " another value of the setting " + setting + " than the routes that " + other + " keeps on " + server + ", which the deployment does not include",
		Expected:    "one value of each setting of a host name on all of its routes",
		Remediation: "deploy " + service + " and " + other + " together, or give both the same value",
	}
}
