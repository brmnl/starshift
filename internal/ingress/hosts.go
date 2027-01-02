package ingress

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// hostSettings are the settings of a route that apply to its host names
// as a whole, whichever route receives a request
// (docs/spec/07-tls-and-request-handling.md, TLS-002).
type hostSettings struct {
	tls      string
	redirect bool
	log      AccessLog
}

// settingsOfHosts returns the settings of the host names of a route.
func settingsOfHosts(route Route) hostSettings {
	return hostSettings{tls: route.TLS, redirect: route.RedirectToHTTPS, log: route.AccessLog}
}

// equal reports whether two settings state the same.
func (h hostSettings) equal(other hostSettings) bool { return len(h.differences(other)) == 0 }

// differences names the keys of a route that state different values.
func (h hostSettings) differences(other hostSettings) []string {
	var keys []string
	if h.tls != other.tls {
		keys = append(keys, "tls")
	}
	// A host name without TLS has no redirect, whatever its routes say.
	if h.redirect != other.redirect && h.tls != tlsOff && other.tls != tlsOff {
		keys = append(keys, "redirect_to_https")
	}
	a, b := h.log, other.log
	if a.Off != b.Off || a.MaskClientAddress != b.MaskClientAddress || a.RedactQuery != b.RedactQuery ||
		!slices.Equal(a.RequestHeaders, b.RequestHeaders) || !slices.Equal(a.ResponseHeaders, b.ResponseHeaders) {
		keys = append(keys, "access_log")
	}
	return keys
}

// Align gives the routes of every other service of the site the settings
// that the routes of one service state for the host names which they
// share. A changed setting of a host name takes effect for all of its
// routes at once, with the first change that a deployment makes for one
// of them (TLS-002). A route that has a shared host name and another one
// is divided, so that the settings of the other one stay.
func (s *Site) Align(service string) {
	wanted := map[string]hostSettings{}
	for _, route := range s.Services[service].Routes {
		for _, host := range route.Hosts {
			wanted[host] = settingsOfHosts(route)
		}
	}
	for name, entry := range s.Services {
		if name == service {
			continue
		}
		var routes []Route
		for _, route := range entry.Routes {
			routes = append(routes, aligned(route, wanted)...)
		}
		entry.Routes = routes
		s.Services[name] = entry
	}
}

// aligned returns a route with the wanted settings of its host names: the
// route itself, or one route for each group of its host names that now
// have different settings, in the order of the host names.
func aligned(route Route, wanted map[string]hostSettings) []Route {
	var routes []Route
	for _, host := range route.Hosts {
		settings, shared := wanted[host]
		if !shared {
			settings = settingsOfHosts(route)
		}
		if at := slices.IndexFunc(routes, func(r Route) bool { return settingsOfHosts(r).equal(settings) }); at >= 0 {
			routes[at].Hosts = append(routes[at].Hosts, host)
			continue
		}
		part := route
		part.Hosts = []string{host}
		part.TLS, part.RedirectToHTTPS, part.AccessLog = settings.tls, settings.redirect, settings.log
		routes = append(routes, part)
	}
	return routes
}

// SettingConflict is a setting of a host name to which the routes of two
// services give different values.
type SettingConflict struct {
	Host string
	// Setting is the key of the route, for example tls.
	Setting string
	// Service is the service with the routes of the run, and Other the
	// one that keeps its routes.
	Service string
	Other   string
}

// SettingConflicts compares the settings that the routes of selected
// services state for their host names with those of the routes that the
// other services of the site keep (TLS-002). It returns the conflicts in
// the order of the host names.
func (s Site) SettingConflicts(selected map[string][]Route) []SettingConflict {
	var found []SettingConflict
	for _, service := range slices.Sorted(maps.Keys(selected)) {
		for _, route := range selected[service] {
			for _, host := range route.Hosts {
				for _, other := range slices.Sorted(maps.Keys(s.Services)) {
					if _, changes := selected[other]; changes {
						continue
					}
					for _, kept := range s.Services[other].Routes {
						if !slices.Contains(kept.Hosts, host) {
							continue
						}
						for _, key := range settingsOfHosts(route).differences(settingsOfHosts(kept)) {
							found = append(found, SettingConflict{Host: host, Setting: key, Service: service, Other: other})
						}
					}
				}
			}
		}
	}
	slices.SortFunc(found, func(a, b SettingConflict) int {
		return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Setting, b.Setting), cmp.Compare(a.Service, b.Service), cmp.Compare(a.Other, b.Other))
	})
	return slices.Compact(found)
}

// Name describes a route in a message: its host names, and its path
// prefixes where it has any.
func (r Route) Name() string {
	text := strings.Join(r.Hosts, ", ")
	if len(r.Paths) > 0 {
		text += " with the paths " + strings.Join(r.Paths, ", ")
	}
	return text
}
