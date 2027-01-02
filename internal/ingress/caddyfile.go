package ingress

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The ingress container as the generated configuration names it
// (docs/design/ingress.md, sections 2 and 3).
const (
	// ConfigDir is the directory of the ingress configuration in the
	// ingress container.
	ConfigDir = "/etc/caddy"
	// httpPort and httpsPort are the ports of the container (ING-005).
	httpPort  = 80
	httpsPort = 443
	// mainHeading begins the first line of every main file, which states
	// the number of the generation.
	mainHeading = "# starshift generation "
	// directive is the directive of the switch module, and placeholder
	// the placeholder that it sets for the forwarding (ING-049).
	directive   = "starshift"
	placeholder = "{starshift.upstream}"
	// tryDuration is the time for which the ingress begins new attempts
	// to open a connection to the container of a request (ING-023).
	tryDuration = "5s"
	// unavailable is the body of the answer of a route in maintenance
	// without a message of its own (ING-037).
	unavailable = "Service unavailable."
)

// The TLS modes of a route in a site record.
const (
	tlsOff      = "off"
	tlsInternal = "internal"
	tlsAuto     = "auto"
)

// ACME names a certificate authority and its root certificate in the
// place of the production directory of Let's Encrypt, for the mode auto.
// No configuration key sets it: a test of the command gives the directory
// of its ACME test server through a hook of the invocation, and the file
// of its root certificate lies below the directory of the ingress
// configuration (docs/spec/07-tls-and-request-handling.md, TLS-003).
type ACME struct {
	// Directory is the URL of the ACME directory.
	Directory string
	// Root is the path in the ingress container of a PEM file with the
	// root certificate of the directory, which Caddy trusts when it talks
	// to the directory, and the root certificate of the certificates that
	// the authority issues, which the certificate check after an
	// activation trusts (TLS-005); or empty.
	Root string
}

// root returns the path of the root certificate that the main file names,
// or an empty string where it names none. The certificate check of the
// mode auto trusts it besides the roots of the ingress container (TLS-005).
func (a *ACME) root() string {
	if a == nil || a.Directory == "" {
		return ""
	}
	return a.Root
}

// MainFile returns the text of the main file of generation n
// (docs/design/ingress.md, section 2). It names the line of the switch
// module that this build writes for, so that a module of another line
// rejects the configuration, and imports the site files of its own
// generation by absolute path.
//
// A request for a host name that no route names is answered with status
// 421 on the HTTP port (ING-026). Over HTTPS the ingress holds no
// certificate for such a name, and a request whose Host header differs
// from the server name of its connection is refused by the server
// option strict_sni_host (F-1004).
func MainFile(n state.Generation, settings Settings) string {
	return mainFile(n, settings, nil)
}

// mainFile returns the text of the main file of generation n, with the
// certificate authority of a test where acme is not nil.
func mainFile(n state.Generation, settings Settings, acme *ACME) string {
	var b strings.Builder
	b.WriteString(mainHeading + strconv.FormatUint(uint64(n), 10) + "; operation " + settings.Operation + "; manual changes are overwritten\n")
	b.WriteString("{\n")
	b.WriteString("\tpersist_config off\n")
	// Redirects are written for exactly the configured host names
	// (TLS-014), and the root certificate of the internal certificate
	// authority is installed into no trust store (TLS-012).
	b.WriteString("\tauto_https disable_redirects\n")
	b.WriteString("\tskip_install_trust\n")
	b.WriteString("\tservers {\n")
	if settings.HTTP3 {
		b.WriteString("\t\tprotocols h1 h2 h3\n")
	} else {
		b.WriteString("\t\tprotocols h1 h2\n")
	}
	b.WriteString("\t\tstrict_sni_host on\n")
	b.WriteString(clientLimits(settings.ClientLimits()))
	b.WriteString("\t}\n")
	if level := strings.ToUpper(settings.LogLevel); level != "" && level != "INFO" {
		b.WriteString("\tlog {\n\t\tlevel " + level + "\n\t}\n")
	}
	b.WriteString("\torder " + directive + " before reverse_proxy\n")
	b.WriteString("\t" + directive + " {\n\t\tline " + strconv.Itoa(Line) + "\n\t}\n")
	if acme != nil && acme.Directory != "" {
		b.WriteString("\tacme_ca " + acme.Directory + "\n")
		if root := acme.root(); root != "" {
			b.WriteString("\tacme_ca_root " + root + "\n")
		}
	}
	b.WriteString("}\n")
	b.WriteString("import " + ConfigDir + "/gen/" + strconv.FormatUint(uint64(n), 10) + "/sites/*.caddy\n")
	b.WriteString(":" + strconv.Itoa(httpPort) + " {\n\trespond 421\n}\n")
	return b.String()
}

// handled is one route of one service, as the block of a host name holds
// it.
type handled struct {
	service string
	entry   Entry
	route   Route
	// prefix is the path prefix, or empty for the route without paths.
	prefix string
}

// SiteFile returns the text of the site file of a project and environment
// in generation n: one block for each host name and protocol, in which
// the route with the longest matching path prefix receives a request
// (ING-022). httpsPublished is the port of the server on which the
// ingress serves HTTPS, which a redirect names when it is not 443
// (TLS-014). accessLogs is the setting ingress.access_log of the server:
// with it, every block of a host name whose access log is not off writes
// one entry for each request (TLS-028, TLS-029).
func SiteFile(n state.Generation, site Site, httpsPublished int, accessLogs bool) string {
	byHost := map[string][]handled{}
	for name, entry := range site.Services {
		for _, route := range entry.Routes {
			for _, host := range route.Hosts {
				if len(route.Paths) == 0 {
					byHost[host] = append(byHost[host], handled{service: name, entry: entry, route: route})
				}
				for _, prefix := range route.Paths {
					byHost[host] = append(byHost[host], handled{service: name, entry: entry, route: route, prefix: prefix})
				}
			}
		}
	}
	hosts := make([]string, 0, len(byHost))
	for host := range byHost {
		hosts = append(hosts, host)
	}
	slices.Sort(hosts)

	var b strings.Builder
	b.WriteString(mainHeading + strconv.FormatUint(uint64(n), 10) + "; " + site.Project + " " + site.Environment + "\n")
	for _, host := range hosts {
		routes := byHost[host]
		// The longest prefix stands first; the route without paths last.
		slices.SortStableFunc(routes, func(a, b handled) int {
			return cmp.Or(cmp.Compare(len(b.prefix), len(a.prefix)), cmp.Compare(a.prefix, b.prefix), cmp.Compare(a.service, b.service))
		})
		// The settings of a host name are those of its first route: a
		// valid configuration gives every route of a host name the same
		// (TLS-002).
		first := routes[0].route
		logged := accessLogs && !first.AccessLog.Off
		body := handlers(site, routes, logged)
		log := ""
		if logged {
			log = accessLog(first.AccessLog)
		}
		name := address(host)
		if first.TLS == tlsOff {
			b.WriteString("http://" + name + ":" + strconv.Itoa(httpPort) + " {\n" + log + body + "}\n")
			continue
		}
		// The mode auto names the ACME issuer, so that the certificate
		// authority is Let's Encrypt alone (TLS-003), and the mode
		// internal the authority of the ingress (TLS-012).
		issuer := "\ttls internal\n"
		if first.TLS == tlsAuto {
			issuer = "\ttls {\n\t\tissuer acme\n\t}\n"
		}
		b.WriteString("https://" + name + ":" + strconv.Itoa(httpsPort) + " {\n" + issuer + log + body + "}\n")
		b.WriteString("http://" + name + ":" + strconv.Itoa(httpPort) + " {\n" + log)
		if first.RedirectToHTTPS {
			target := "https://" + name
			if httpsPublished != httpsPort {
				target += ":" + strconv.Itoa(httpsPublished)
			}
			if logged {
				b.WriteString(appended(site, "", "\t"))
			}
			b.WriteString("\tredir " + target + "{uri} 308\n")
		} else {
			b.WriteString(body)
		}
		b.WriteString("}\n")
	}
	return b.String()
}

// address returns a host name as a site address holds it: an IPv6 address
// in brackets.
func address(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
		return "[" + host + "]"
	}
	return host
}

// accessLog returns the directive log of the block of a host name
// (TLS-028, TLS-029; F-1152): one JSON object for each request on the
// standard error stream of the ingress container, without the request
// headers and the response headers, which an entry holds only by the
// fields that the handlers append, with every address field masked and
// the query removed where the host name asks for it.
func accessLog(log AccessLog) string {
	var b strings.Builder
	b.WriteString("\tlog {\n\t\toutput stderr\n\t\tformat filter {\n\t\t\twrap json\n\t\t\tfields {\n")
	b.WriteString("\t\t\t\trequest>headers delete\n\t\t\t\tresp_headers delete\n")
	if log.MaskClientAddress {
		for _, field := range []string{"request>remote_ip", "request>client_ip"} {
			b.WriteString("\t\t\t\t" + field + " ip_mask {\n\t\t\t\t\tipv4 24\n\t\t\t\t\tipv6 48\n\t\t\t\t}\n")
		}
	}
	if log.RedactQuery {
		b.WriteString("\t\t\t\trequest>uri regexp \\?.*$ \"\"\n")
	}
	b.WriteString("\t\t\t}\n\t\t}\n\t}\n")
	return b.String()
}

// appended returns the fields that the handler of a route appends to the
// entry of the access log (TLS-028): the project, the environment and the
// service of the route, and the headers that the access log of the host
// name names. A request header is read from the request, and a response
// header from the response of the service, which the forwarding received
// (F-1152). indent is the indentation of the lines.
func appended(site Site, service, indent string) string {
	var b strings.Builder
	b.WriteString(indent + "log_append project " + site.Project + "\n")
	b.WriteString(indent + "log_append environment " + site.Environment + "\n")
	if service != "" {
		b.WriteString(indent + "log_append service " + service + "\n")
	}
	return b.String()
}

// headerFields returns the fields of the headers that the access log of a
// route names.
func headerFields(log AccessLog, forwards bool) string {
	var b strings.Builder
	for _, name := range log.RequestHeaders {
		b.WriteString("\t\tlog_append request_header." + name + " {http.request.header." + name + "}\n")
	}
	if forwards {
		for _, name := range log.ResponseHeaders {
			b.WriteString("\t\tlog_append response_header." + name + " {http.reverse_proxy.header." + name + "}\n")
		}
	}
	return b.String()
}

// handlers returns the handlers of the block of one host name: one for
// each route, and the answer 404 for a request that no route receives.
// With logged, each handler appends the fields of the access log.
func handlers(site Site, routes []handled, logged bool) string {
	app := site.App()
	var b strings.Builder
	open := false
	fields := func(h handled) string {
		if !logged {
			return ""
		}
		return appended(site, h.service, "\t\t") + headerFields(h.route.AccessLog, h.entry.Forwards() && !h.entry.InMaintenance())
	}
	for index, h := range routes {
		if h.prefix == "" {
			// A host name has at most one route without paths (ING-025).
			if open {
				continue
			}
			open = true
			b.WriteString("\thandle {\n" + fields(h) + handler(app, h) + "\t}\n")
			continue
		}
		matcher := "@p" + strconv.Itoa(index)
		b.WriteString("\t" + matcher + " path " + h.prefix + " " + h.prefix + "/*\n")
		b.WriteString("\thandle " + matcher + " {\n" + fields(h) + handler(app, h) + "\t}\n")
	}
	if !open {
		b.WriteString("\thandle {\n")
		if logged {
			b.WriteString(appended(site, "", "\t\t"))
		}
		b.WriteString("\t\trespond 404\n\t}\n")
	}
	return b.String()
}

// handler returns the handler of one route (docs/design/ingress.md,
// section 9). A route that forwards admits the request directly before
// the forwarding, which takes the upstream alias from the placeholder of
// the switch module and the port from the route, and which names one
// upstream, no load balancing between containers and no health check
// (ING-023).
func handler(app string, h handled) string {
	switch {
	case h.entry.InMaintenance():
		return "\t\trespond \"" + unavailable + "\" 503\n"
	case !h.entry.Forwards():
		return "\t\trespond 503\n"
	}
	var b strings.Builder
	if h.route.StripPrefix && h.prefix != "" {
		b.WriteString("\t\turi strip_prefix " + h.prefix + "\n")
	}
	b.WriteString("\t\t" + directive + " " + app + " " + h.service + "\n")
	b.WriteString("\t\treverse_proxy " + placeholder + ":" + strconv.Itoa(h.route.Port) + " {\n")
	b.WriteString("\t\t\tlb_try_duration " + tryDuration + "\n")
	b.WriteString("\t\t\ttransport http {\n")
	if h.route.ConnectTimeout != "" && h.route.ConnectTimeout != "0s" {
		b.WriteString("\t\t\t\tdial_timeout " + h.route.ConnectTimeout + "\n")
	}
	if h.route.ResponseHeaderTimeout != "" && h.route.ResponseHeaderTimeout != "0s" {
		b.WriteString("\t\t\t\tresponse_header_timeout " + h.route.ResponseHeaderTimeout + "\n")
	}
	b.WriteString("\t\t\t}\n")
	b.WriteString("\t\t}\n")
	return b.String()
}

// clientLimits returns the timeouts and the limit for clients of the
// server options (TLS-024). Every value is written, also a default, so
// that another version of Caddy does not change it. Caddy puts its own
// default in the place of a zero, and a negative duration turns a limit
// off (F-2951).
func clientLimits(limits ClientLimits) string {
	written := func(d time.Duration) string {
		if d <= 0 {
			return "-1s"
		}
		return d.String()
	}
	return "\t\ttimeouts {\n" +
		"\t\t\tread_header " + written(limits.ReadHeader) + "\n" +
		"\t\t\tread_body_idle " + written(limits.ReadBodyIdle) + "\n" +
		"\t\t\twrite_idle " + written(limits.WriteIdle) + "\n" +
		"\t\t\tidle " + written(limits.Idle) + "\n" +
		"\t\t}\n" +
		"\t\tmax_header_size " + strconv.FormatInt(limits.MaxHeaderSize, 10) + "\n"
}
