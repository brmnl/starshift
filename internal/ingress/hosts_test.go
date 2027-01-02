package ingress

import (
	"slices"
	"strings"
	"testing"
)

// described writes the routes of a service in one line.
func described(routes []Route) string {
	var parts []string
	for _, route := range routes {
		part := strings.Join(route.Hosts, ",") + " " + route.TLS
		if route.RedirectToHTTPS {
			part += " redirect"
		}
		if route.AccessLog.Off {
			part += " unlogged"
		}
		parts = append(parts, part+" "+strings.Join(route.Paths, ","))
	}
	return strings.Join(parts, "; ")
}

// Align gives the routes of the other services the settings of the host
// names that they share with the changed service, and changes no setting
// of a host name that is not shared.
//
// Spec: TLS-002
func TestSite_Align(t *testing.T) {
	kept := []string{"/api"}
	site := Site{Services: map[string]Entry{
		"web": {Routes: []Route{{Hosts: []string{"shop.example.com"}, TLS: tlsAuto, RedirectToHTTPS: true, AccessLog: AccessLog{Off: true}}}},
		"api": {Routes: []Route{{Hosts: []string{"shop.example.com", "api.example.com"}, Paths: kept, TLS: tlsInternal, RedirectToHTTPS: true}}},
		"doc": {Routes: []Route{{Hosts: []string{"doc.example.com"}, TLS: tlsOff}}},
	}}
	site.Align("web")
	for service, want := range map[string]string{
		"web": "shop.example.com auto redirect unlogged ",
		"api": "shop.example.com auto redirect unlogged /api; api.example.com internal redirect /api",
		"doc": "doc.example.com off ",
	} {
		if got := described(site.Services[service].Routes); got != want {
			t.Errorf("routes of %s: got %q, want %q", service, got, want)
		}
	}
	before := described(site.Services["api"].Routes)
	site.Align("web")
	if got := described(site.Services["api"].Routes); got != before {
		t.Errorf("routes of api after a second change: got %q, want %q", got, before)
	}
}

// The conflicts name the host name, the setting and both services. A
// redirect is no setting of its own where a route has no TLS, and a
// service of the run is not compared with its own entry.
//
// Spec: TLS-002
func TestSite_SettingConflicts(t *testing.T) {
	site := Site{Services: map[string]Entry{
		"web": {Routes: []Route{{Hosts: []string{"shop.example.com"}, TLS: tlsInternal}}},
		"api": {Routes: []Route{{Hosts: []string{"shop.example.com"}, Paths: []string{"/api"}, TLS: tlsInternal, RedirectToHTTPS: true}}},
	}}
	tests := []struct {
		name  string
		route Route
		want  []SettingConflict
	}{
		{"the_same_settings", Route{TLS: tlsInternal, RedirectToHTTPS: true}, nil},
		{"another_mode", Route{TLS: tlsAuto, RedirectToHTTPS: true}, []SettingConflict{{"shop.example.com", "tls", "web", "api"}}},
		{"no_tls", Route{TLS: tlsOff}, []SettingConflict{{"shop.example.com", "tls", "web", "api"}}},
		{"no_redirect", Route{TLS: tlsInternal}, []SettingConflict{{"shop.example.com", "redirect_to_https", "web", "api"}}},
		{"another_access_log", Route{TLS: tlsInternal, RedirectToHTTPS: true, AccessLog: AccessLog{RedactQuery: true}}, []SettingConflict{{"shop.example.com", "access_log", "web", "api"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.route.Hosts = []string{"shop.example.com"}
			if got := site.SettingConflicts(map[string][]Route{"web": {tt.route}}); !slices.Equal(got, tt.want) {
				t.Errorf("SettingConflicts: got %+v, want %+v", got, tt.want)
			}
		})
	}
	if got := site.SettingConflicts(map[string][]Route{"web": {{Hosts: []string{"other.example.com"}, TLS: tlsOff}}}); len(got) != 0 {
		t.Errorf("SettingConflicts of a host name that no other service has: got %+v, want none", got)
	}
}
