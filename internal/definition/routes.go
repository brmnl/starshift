package definition

import (
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
)

// The TLS modes of a route that a definition can hold
// (docs/spec/07-tls-and-request-handling.md, TLS-001).
const (
	// TLSOff serves the host names of the route over HTTP only (TLS-013).
	TLSOff = "off"
	// TLSInternal lets the ingress issue the certificate from the
	// certificate authority that it runs on the server (TLS-012).
	TLSInternal = "internal"
	// TLSAuto lets the ingress obtain and renew a publicly trusted
	// certificate for each host name (TLS-003).
	TLSAuto = "auto"
)

// The methods of the HTTP probe (docs/spec/08-services.md, SVC-016).
const (
	MethodGet  = "GET"
	MethodHead = "HEAD"
)

// Route is one route of a service as the ingress configuration takes it
// (docs/spec/06-ingress.md, ING-020). It is no part of the definition of
// a container and of its hash: routes belong to the ingress configuration
// (docs/spec/04-deployment-and-releases.md, REL-002).
type Route struct {
	// Hosts holds the host names of the route, in lower case and in their
	// order (ING-021).
	Hosts []string `json:"hosts"`
	// Paths holds the path prefixes of the route. Empty means every path
	// (ING-022).
	Paths []string `json:"paths"`
	// StripPrefix removes the matched prefix before the request is
	// forwarded.
	StripPrefix bool `json:"strip_prefix"`
	// Port is the port of the container that the route forwards to
	// (ING-023).
	Port int `json:"port"`
	// TLS is the TLS mode of the host names: TLSOff, TLSInternal or
	// TLSAuto.
	TLS string `json:"tls"`
	// RedirectToHTTPS states that a request over HTTP is answered with a
	// redirect to HTTPS (TLS-014). It is false with TLSOff.
	RedirectToHTTPS bool `json:"redirect_to_https"`
	// ConnectTimeout and ResponseHeaderTimeout are the timeouts towards
	// the service (TLS-025). Zero for the second means no limit.
	ConnectTimeout        Duration `json:"connect_timeout"`
	ResponseHeaderTimeout Duration `json:"response_header_timeout"`
	// AccessLog is the access log of the host names of the route
	// (TLS-028, TLS-029), a setting of the host name (TLS-002).
	AccessLog AccessLog `json:"access_log"`
}

// AccessLog is what the access log of a host name holds
// (docs/spec/07-tls-and-request-handling.md, TLS-028 and TLS-029). The
// zero value is the default: entries are written, with no request and no
// response header, with the query and the client address in full.
type AccessLog struct {
	// Off turns the access log of the host name off.
	Off bool `json:"off"`
	// RequestHeaders and ResponseHeaders are the names of the headers
	// that an entry includes.
	RequestHeaders  []string `json:"request_headers"`
	ResponseHeaders []string `json:"response_headers"`
	// MaskClientAddress sets the last 8 bits of an IPv4 address and the
	// last 80 bits of an IPv6 address of every address field to zero.
	MaskClientAddress bool `json:"mask_client_address"`
	// RedactQuery writes the path without the query.
	RedactQuery bool `json:"redact_query"`
}

// Probe holds the keys of the HTTP probe of a service with a route, each
// with the value in effect (SVC-016). The interval and the timeout of a
// probe are those of Health.
type Probe struct {
	// Path is the path of the request, with its optional query.
	Path string `json:"path"`
	// Port is the port of the container that the request goes to.
	Port int `json:"port"`
	// Method is MethodGet or MethodHead.
	Method string `json:"method"`
	// Headers holds the request headers that the configuration sets.
	Headers map[string]string `json:"headers"`
	// Status holds the statuses with which a probe passes, each as a code
	// or as a range "<low>-<high>", in ascending order.
	Status []string `json:"status"`
	// Passes is the number of consecutive probes that must pass.
	Passes int `json:"passes"`
}

// Accepts reports whether a probe that was answered with the status
// passes.
func (p Probe) Accepts(status int) bool {
	for _, entry := range p.Status {
		low, high, ranged := strings.Cut(entry, "-")
		from, err := strconv.Atoi(low)
		if err != nil {
			continue
		}
		to := from
		if ranged {
			if to, err = strconv.Atoi(high); err != nil {
				continue
			}
		}
		if status >= from && status <= to {
			return true
		}
	}
	return false
}

// The keys of a route whose part of the ingress configuration is not
// built yet, each with the requirement that owns it. A key is named when
// the route sets it.
func unsupportedOfRoute() [][2]string {
	return [][2]string{
		{"snippets", "ING-013: operator-defined snippets"},
		{"basic_auth", "TLS-019: basic authentication"},
		{"allow_ips", "TLS-021: the list of allowed addresses"},
		{"client_certificates", "TLS-022: client certificates"},
		{"max_body_size", "TLS-026: the limit of a request body"},
		{"buffering", "TLS-027: buffering"},
	}
}

// accessLog reads the key access_log of a route, which the configuration
// writes as a boolean or as a map (TLS-028, TLS-029).
func (r *reader) accessLog(route *config.Node) AccessLog {
	held := child(route, "access_log")
	switch {
	case held == nil:
		return AccessLog{RequestHeaders: []string{}, ResponseHeaders: []string{}}
	case held.Kind == config.KindScalar:
		return AccessLog{Off: held.Text == wordFalse, RequestHeaders: []string{}, ResponseHeaders: []string{}}
	}
	keys := r.below("access_log")
	defer r.take(keys)
	log := AccessLog{
		RequestHeaders:    keys.list(held, "request_headers"),
		ResponseHeaders:   keys.list(held, "response_headers"),
		MaskClientAddress: keys.flag(held, "mask_client_address"),
		RedactQuery:       keys.flag(held, "redact_query"),
	}
	if enabled := child(held, "enabled"); enabled != nil && enabled.Kind == config.KindScalar {
		log.Off = enabled.Text == wordFalse
	}
	if log.RequestHeaders == nil {
		log.RequestHeaders = []string{}
	}
	if log.ResponseHeaders == nil {
		log.ResponseHeaders = []string{}
	}
	return log
}

// IngressNetwork returns the name of the ingress network of a project and
// environment on a server (docs/spec/00-overview.md, section 4.1).
func IngressNetwork(project, environment string) string {
	return project + "-" + environment + "-ingress"
}

// routed reports whether the map of a service holds a route.
func routed(service *config.Node) bool {
	held := child(service, "routes")
	return held != nil && len(held.Items) > 0
}

// routes reads the routes of a service. It returns an *UnsupportedError
// for a route that uses a key whose part of the ingress configuration is
// not built yet.
func (r *reader) routes(name string, service *config.Node) ([]Route, error) {
	held := child(service, "routes")
	if held == nil {
		return nil, nil
	}
	if held.Kind != config.KindList {
		r.fail("routes", "is no list")
		return nil, nil
	}
	routes := make([]Route, 0, len(held.Items))
	for index, item := range held.Items {
		at := "routes[" + strconv.Itoa(index) + "]"
		if item == nil || item.Kind != config.KindMap {
			r.fail(at, "is no map")
			return nil, nil
		}
		keys := r.below(at)
		for _, key := range unsupportedOfRoute() {
			if set := child(item, key[0]); set != nil && (len(set.Items) > 0 || len(set.Entries) > 0 || set.Kind == config.KindScalar) {
				return nil, &UnsupportedError{Service: name, Key: at + "." + key[0], Requirement: key[1]}
			}
		}
		route := Route{
			Paths:       keys.list(item, "paths"),
			StripPrefix: keys.flag(item, "strip_prefix"),
			Port:        keys.count(item, "port"),
			AccessLog:   keys.accessLog(item),
		}
		for _, host := range keys.list(item, "hosts") {
			route.Hosts = append(route.Hosts, strings.ToLower(host))
		}
		mode, unsupported := tlsMode(item)
		if unsupported != "" {
			return nil, &UnsupportedError{Service: name, Key: at + ".tls", Requirement: unsupported}
		}
		route.TLS = mode
		if mode != TLSOff {
			route.RedirectToHTTPS = true
			if set := child(item, "redirect_to_https"); set != nil {
				route.RedirectToHTTPS = keys.flag(item, "redirect_to_https")
			}
		}
		timeouts := child(item, "timeouts")
		limits := keys.below("timeouts")
		route.ConnectTimeout = limits.period(timeouts, "connect", false)
		route.ResponseHeaderTimeout = limits.period(timeouts, "response_header", false)
		keys.take(limits)
		if len(route.Hosts) == 0 {
			keys.fail("hosts", "has no value")
		}
		if route.Port == 0 {
			keys.fail("port", "has no value")
		}
		r.take(keys)
		routes = append(routes, route)
	}
	return routes, nil
}

// tlsMode returns the TLS mode of a route, which the configuration writes
// as a string, as the boolean false or as a map with the key mode
// (TLS-001). It returns the requirement of a mode that is not built yet.
func tlsMode(route *config.Node) (mode, unsupported string) {
	held := child(route, "tls")
	text := ""
	switch {
	case held == nil:
	case held.Kind == config.KindScalar:
		text = held.Text
	case held.Kind == config.KindMap:
		if named := child(held, "mode"); named != nil && named.Kind == config.KindScalar {
			text = named.Text
		}
	}
	switch text {
	case TLSOff, wordFalse:
		return TLSOff, ""
	case TLSInternal:
		return TLSInternal, ""
	case TLSAuto, "":
		// The mode auto is the default (TLS-001).
		return TLSAuto, ""
	case "files":
		return "", "TLS-009: supplied certificates"
	}
	return "", ""
}

// probe reads the keys of the HTTP probe of a service with a route.
func (r *reader) probe(service *config.Node) *Probe {
	held := child(service, "health")
	keys := r.below("health")
	defer r.take(keys)
	p := &Probe{
		Path:    keys.required(held, "path"),
		Port:    keys.count(held, "port"),
		Method:  keys.required(held, "method"),
		Headers: keys.strings(held, "headers"),
		Passes:  keys.count(held, "passes"),
	}
	if p.Headers == nil {
		p.Headers = map[string]string{}
	}
	switch status := child(held, "status"); {
	case status == nil:
	case status.Kind == config.KindScalar:
		p.Status = []string{status.Text}
	default:
		p.Status = keys.list(held, "status")
	}
	slices.Sort(p.Status)
	p.Status = slices.Compact(p.Status)
	switch {
	case p.Port == 0:
		keys.fail("port", "has no value")
	case len(p.Status) == 0:
		keys.fail("status", "has no value")
	case p.Passes == 0:
		keys.fail("passes", "has no value")
	case p.Method != MethodGet && p.Method != MethodHead:
		keys.fail("method", "is neither GET nor HEAD")
	}
	return p
}

// tree returns the route as a value of the canonical form, with the name
// of its service: the route definitions are a part of the manifest of a
// release (docs/spec/04-deployment-and-releases.md, REL-001).
func (r Route) tree(service string) object {
	return object{
		"service":                 service,
		"hosts":                   texts(append([]string{}, r.Hosts...)),
		"paths":                   texts(append([]string{}, r.Paths...)),
		"strip_prefix":            r.StripPrefix,
		"port":                    int64(r.Port),
		"tls":                     r.TLS,
		"redirect_to_https":       r.RedirectToHTTPS,
		"connect_timeout":         r.ConnectTimeout.String(),
		"response_header_timeout": r.ResponseHeaderTimeout.String(),
		"access_log": object{
			"off":                 r.AccessLog.Off,
			"request_headers":     texts(append([]string{}, r.AccessLog.RequestHeaders...)),
			"response_headers":    texts(append([]string{}, r.AccessLog.ResponseHeaders...)),
			"mask_client_address": r.AccessLog.MaskClientAddress,
			"redact_query":        r.AccessLog.RedactQuery,
		},
	}
}
