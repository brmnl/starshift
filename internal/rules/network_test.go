package rules

import (
	"go/ast"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// networkPackages returns the packages of the standard library that open
// connections for their caller. An entry that ends with "/" covers every
// package below it.
func networkPackages() []string {
	return []string{"net/http", "net/http/", "net/rpc", "net/rpc/", "net/smtp"}
}

// networkMembers returns, by package, the members that open or accept a
// connection or look up a name. For the package net, every member whose
// name begins with "Dial", "Listen" or "Lookup" counts as well.
func networkMembers() map[string][]string {
	return map[string][]string{
		"crypto/tls": {"Dial", "DialWithDialer", "Dialer", "Listen", "NewListener"},
		"net":        {"DefaultResolver", "Dialer", "FileConn", "FileListener", "FilePacketConn", "ListenConfig", "Resolver"},
		"syscall":    {"Connect", "Socket"},
	}
}

// networkPlaces returns the packages of the product that may open a
// connection themselves. SEC-020 allows three purposes: the local registry
// on loopback addresses, the resolution of the host names of routes
// through the resolver of the operator machine, and the connections to the
// addresses of a host name whose certificate is pending. Every other connection is
// opened by the OpenSSH client and by Docker.
func networkPlaces() []place {
	return []place{
		{
			pkg: "internal/transfer",
			reason: "SEC-020, row \"To the local registry, on loopback addresses\": the checks of the local registry (IMG-026, IMG-033) send requests to it on 127.0.0.1 of the operator machine; " +
				"the client uses no proxy and no default client or transport, and its dialler refuses every address other than 127.0.0.1",
		},
		{
			pkg: "internal/lookup",
			reason: "SEC-020, row \"Resolution of the host names of routes with tls: auto\": the checks of TLS-006 ask the resolver of the operator machine for the addresses of a host name; " +
				"the package looks up names and opens no connection to an address",
		},
		{
			pkg: "internal/dial",
			reason: "SEC-020, row \"TCP connections to the ports 80 and 443 of the addresses of a host name\": the warning about a pending certificate (TLS-005) states whether the operator machine reaches them; " +
				"the package opens a connection and closes it without sending or reading a byte",
		},
	}
}

// networkSpeakers returns the packages of the product that speak a
// protocol of networkPackages() over a stream that another program
// opened. Such a package may import these packages. It opens no
// connection: the members that dial, listen or look up a name, and the
// members of httpDefaults(), stay findings in it.
func networkSpeakers() []place {
	return []place{
		{
			pkg: "internal/engine/stream",
			reason: "the client of the Engine API (HST-032): it imports net/http for the HTTP client that speaks over the engine stream and for the response hook of the library, " +
				"which states the status of an answer; the one dialler of that client opens a session of the shared SSH connection and no network connection, " +
				"and the client is created without a proxy and with none of the options that read the environment",
		},
	}
}

// httpDefaults returns the members of net/http that send a request
// through the default client or transport of the standard library, read a
// proxy from the environment, or accept connections. A package of
// networkSpeakers() uses none of them.
func httpDefaults() []string {
	return []string{
		"DefaultClient", "DefaultTransport", "Get", "Head", "ListenAndServe", "ListenAndServeTLS",
		"Post", "PostForm", "ProxyFromEnvironment", "Serve", "ServeTLS", "Server",
	}
}

func networkRule() rule {
	return rule{
		text: "starshift opens network connections only for the purposes of SEC-020, and almost all of them are opened by ssh and by Docker: " +
			"no package of the product imports an HTTP client or server, dials, listens or looks up a name, except the listed ones",
		written: "docs/spec/16-security.md, SEC-020 and SEC-010; docs/design/threat-model.md, section 7, row 18",
		exception: "a package that opens a connection for a purpose of the table of SEC-020 goes into networkPlaces() in internal/rules/network_test.go, " +
			"with the row of that table as the reason; a package that speaks HTTP over a stream that another program opened, and opens no connection, " +
			"goes into networkSpeakers() with the reason",
	}
}

// The check covers this row in part:
//
//   - SEC-027, row "Network connections (SEC-020, SEC-021)": the program
//     itself holds no code that opens a connection, so the connections
//     of an invocation are those of the programs it starts.
//
// It reads the imports and the names of the standard library. It cannot
// see a connection that another module opens, such as a client of Docker
// Engine, which TestProductCode_ReachesDockerThroughOneInterface confines
// to one package, or the connections of the programs that are started,
// which the recording of connections per process covers.
//
// Spec: SEC-020, SEC-027
func TestProductCode_OpensNoConnection(t *testing.T) {
	t.Parallel()
	report(t, networkRule(), checkNetwork(product(loadModule(t), testSupport()), networkPlaces(), networkSpeakers()))
}

// checkNetwork reports, outside the listed packages, every import of a
// package that opens connections and every use of a member that dials,
// listens or looks up a name. A package of the speakers may import these
// packages; in it, the members that open a connection stay findings, and
// so does every member of httpDefaults().
func checkNetwork(files []*source, places, speakers []place) []finding {
	members := networkMembers()
	var findings []finding
	for _, file := range files {
		if within(file.pkg, places) {
			continue
		}
		speaks := within(file.pkg, speakers)
		for _, spec := range file.syntax.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err == nil && covers(networkPackages(), imported) && !speaks {
				findings = append(findings, file.at(spec, "got an import of %s, want no package that opens connections outside the packages of networkPlaces() and networkSpeakers()", imported))
			}
		}
		file.walk(func(_ *ast.FuncDecl, node ast.Node) {
			selected, ok := node.(*ast.SelectorExpr)
			if !ok {
				return
			}
			imported, member, ok := file.selector(selected)
			if !ok {
				return
			}
			opens := slices.Contains(members[imported], member)
			if imported == "net" {
				for _, prefix := range []string{"Dial", "Listen", "Lookup"} {
					opens = opens || strings.HasPrefix(member, prefix)
				}
			}
			if opens {
				findings = append(findings, file.at(selected, "got %s.%s, which opens or accepts a connection or looks up a name, want that in the packages of networkPlaces() only",
					defaultName(imported), member))
			}
			if speaks && imported == "net/http" && slices.Contains(httpDefaults(), member) {
				findings = append(findings, file.at(selected, "got http.%s, which uses the default client of the standard library, reads a proxy from the environment or accepts connections, "+
					"want none of these in a package of networkSpeakers()", member))
			}
		})
	}
	return findings
}

func TestCheckNetwork(t *testing.T) {
	places := []place{{pkg: "internal/registry", reason: "the sample"}}
	speakers := []place{{pkg: "internal/engine/stream", reason: "the sample"}}
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{
			name: "addresses_as_text_and_a_listed_package",
			texts: map[string]string{
				"internal/app/app.go": `package app

import (
	"net"
	"net/netip"
	"net/url"
)

func valid(address, port, link string) bool {
	_, errAddress := netip.ParseAddr(address)
	_, errLink := url.Parse(link)
	return errAddress == nil && errLink == nil && net.JoinHostPort(address, port) != "" && net.ParseIP(address) != nil
}
`,
				"internal/registry/local/listen.go": `package local

import (
	"net"
	"net/http"
)

func serve(handler http.Handler) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	return http.Serve(listener, handler)
}
`,
			},
		},
		{
			name: "connections_opened_by_the_product",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"context"
	"crypto/tls"
	"net"
	"net/http" // finding
	"net/http/httputil" // finding
	"syscall"
)

func open(ctx context.Context) {
	_, _ = http.Get("https://example.com/version")
	_, _ = net.Dial("tcp", "example.com:443") // finding
	_, _ = net.DialTimeout("tcp", "example.com:443", 0) // finding
	_, _ = (&net.Dialer{}).DialContext(ctx, "tcp", "example.com:443") // finding
	_, _ = net.Listen("tcp", ":0") // finding
	_, _ = net.ListenPacket("udp", ":0") // finding
	_, _ = net.LookupHost("example.com") // finding
	_, _ = net.DefaultResolver.LookupHost(ctx, "example.com") // finding
	_, _ = tls.Dial("tcp", "example.com:443", nil) // finding
	_, _ = syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0) // finding
	_ = httputil.DumpRequest
}
`},
		},
		{
			name: "package_that_speaks_over_a_stream",
			texts: map[string]string{"internal/engine/stream/stream.go": `package stream

import (
	"context"
	"net"
	"net/http"
)

func client(dial func(ctx context.Context, network, address string) (net.Conn, error)) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: dial}}
}

func status(response *http.Response) bool { return response.StatusCode == http.StatusNotFound }
`},
		},
		{
			name: "package_that_speaks_and_opens_a_connection",
			texts: map[string]string{"internal/engine/stream/stream.go": `package stream

import (
	"net"
	"net/http"
)

func open() {
	_, _ = net.Dial("tcp", "example.com:2375") // finding
	_, _ = http.Get("http://example.com:2375/info") // finding
	_ = http.DefaultClient // finding
	_ = &http.Transport{Proxy: http.ProxyFromEnvironment} // finding
	_ = http.ListenAndServe(":0", nil) // finding
}
`},
		},
		{
			name: "package_under_another_name",
			texts: map[string]string{"internal/app/app.go": `package app

import network "net"

func open() {
	_, _ = network.Dial("tcp", "example.com:443") // finding
}
`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkNetwork(sample(t, tt.texts), places, speakers), tt.texts)
		})
	}
}
