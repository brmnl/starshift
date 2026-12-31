package trafficswitch

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
)

// adapt adapts a Caddyfile to the configuration of Caddy.
func adapt(t *testing.T, text string) (string, error) {
	t.Helper()
	adapted, warnings, err := caddyconfig.GetAdapter("caddyfile").Adapt([]byte(text), nil)
	for _, warning := range warnings {
		t.Errorf("warning: %s", warning.Message)
	}
	return string(adapted), err
}

const (
	// options is the global section of a generated configuration: the
	// place of the handler, and the line and the directory of the module.
	options = "{\n\torder starshift before reverse_proxy\n\tstarshift {\n\t\tline 1\n\t\tdirectory /etc/caddy/upstreams\n\t}\n}\n"
	// handlerText is the handler that the directive of the tests gives.
	handlerText = `{"app":"shop-production","directory":"/etc/caddy/upstreams","handler":"starshift","line":1,"service":"web"}`
)

// The directive names the application and the service and no path, the
// global options name the line, the directory and the order, and the handler
// stands directly before the reverse proxy and after the handlers that
// refuse a request.
//
// Spec: ING-049
func TestCaddyfile(t *testing.T) {
	// The directives are written in another order than they are evaluated.
	site := "http://shop.test {\n\treverse_proxy {starshift.upstream}:8080\n\tstarshift shop-production web\n\tbasic_auth {\n\t\tuser hash\n\t}\n\trequest_body {\n\t\tmax_size 1MB\n\t}\n}\n"
	got, err := adapt(t, options+site)
	if err != nil {
		t.Fatal(err)
	}
	admission := strings.Index(got, handlerText)
	forwarding := strings.Index(got, `"handler":"reverse_proxy"`)
	if admission < 0 || forwarding < 0 || admission > forwarding {
		t.Fatalf("adapted configuration: the handler %s is missing or not before reverse_proxy: %s", handlerText, got)
	}
	for _, earlier := range []string{`"handler":"authentication"`, `"handler":"request_body"`} {
		if at := strings.Index(got, earlier); at < 0 || at > admission {
			t.Errorf("adapted configuration: %s is missing or not before the admission: %s", earlier, got)
		}
	}
	if between := got[admission+len(handlerText) : forwarding]; strings.Contains(between, `"handler"`) {
		t.Errorf("adapted configuration: a handler stands between the admission and reverse_proxy: %s", between)
	}
	if !strings.Contains(got, `{"dial":"{starshift.upstream}:8080"}`) {
		t.Errorf("adapted configuration: the upstream address is not the placeholder: %s", got)
	}
	// Without a directory in the global option, the handler names none and
	// uses the directory of the ingress container.
	short := "{\n\torder starshift before reverse_proxy\n\tstarshift {\n\t\tline 1\n\t}\n}\nhttp://shop.test {\n\tstarshift shop-production web\n\treverse_proxy {starshift.upstream}:8080\n}\n"
	if got, err := adapt(t, short); err != nil || !strings.Contains(got, `{"app":"shop-production","handler":"starshift","line":1,"service":"web"}`) {
		t.Errorf("adaptation without a directory: got %s and error %v, want a handler without a directory", got, err)
	}
	// The configuration is one that Caddy accepts as JSON.
	var config caddy.Config
	if err := json.Unmarshal([]byte(got), &config); err != nil {
		t.Errorf("adapted configuration: %v", err)
	}

	refused := []struct {
		name string
		text string
		want string
	}{
		{
			name: "no_order",
			text: "{\n\tstarshift {\n\t\tline 1\n\t\tdirectory /etc/caddy/upstreams\n\t}\n}\nhttp://shop.test {\n\tstarshift shop-production web\n}\n",
			want: "not an ordered HTTP handler",
		},
		{name: "no_global_option", text: "{\n\torder starshift before reverse_proxy\n}\nhttp://shop.test {\n\tstarshift shop-production web\n}\n", want: "global option starshift"},
		{name: "no_service", text: options + "http://shop.test {\n\tstarshift shop-production\n}\n", want: "wrong argument count"},
		{name: "path_as_third_argument", text: options + "http://shop.test {\n\tstarshift shop-production web /etc/caddy/upstreams/web\n}\n", want: "wrong argument count"},
		{name: "block", text: options + "http://shop.test {\n\tstarshift shop-production web {\n\t\tfile /etc/passwd\n\t}\n}\n", want: "takes no block"},
		{name: "option_without_line", text: "{\n\tstarshift {\n\t\tdirectory /etc/caddy/upstreams\n\t}\n}\n", want: "names the line"},
		{name: "option_without_settings", text: "{\n\tstarshift\n}\n", want: "names the line"},
		{name: "option_with_argument", text: "{\n\tstarshift 1\n}\n", want: "wrong argument count"},
		{name: "option_twice", text: "{\n\tstarshift {\n\t\tline 1\n\t\tdirectory /a\n\t}\n\tstarshift {\n\t\tline 1\n\t\tdirectory /b\n\t}\n}\n", want: "more than once"},
		{name: "line_twice", text: "{\n\tstarshift {\n\t\tline 1\n\t\tline 2\n\t\tdirectory /a\n\t}\n}\n", want: "more than once"},
		{name: "directory_twice", text: "{\n\tstarshift {\n\t\tline 1\n\t\tdirectory /a\n\t\tdirectory /b\n\t}\n}\n", want: "more than once"},
		{name: "line_that_is_no_number", text: "{\n\tstarshift {\n\t\tline one\n\t\tdirectory /a\n\t}\n}\n", want: "number from 1 to 9999"},
		{name: "line_zero", text: "{\n\tstarshift {\n\t\tline 0\n\t\tdirectory /a\n\t}\n}\n", want: "number from 1 to 9999"},
		{name: "line_with_sign", text: "{\n\tstarshift {\n\t\tline -1\n\t\tdirectory /a\n\t}\n}\n", want: "number from 1 to 9999"},
		{name: "unknown_setting", text: "{\n\tstarshift {\n\t\tline 1\n\t\tdirectory /a\n\t\twatch on\n\t}\n}\n", want: "unknown setting"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			got, err := adapt(t, tt.text)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("adaptation: got %q and error %v, want an error that names %q", got, err, tt.want)
			}
		})
	}
}

// A line of the global option that this module does not speak is adapted,
// and refused when the configuration is loaded.
//
// Spec: ING-049
func TestCaddyfile_AnotherLine(t *testing.T) {
	text := strings.Replace(options, "line 1", "line 2", 1) + "http://shop.test {\n\tstarshift shop-production web\n\treverse_proxy {starshift.upstream}:8080\n}\n"
	got, err := adapt(t, text)
	if err != nil || !strings.Contains(got, `"line":2`) {
		t.Fatalf("adaptation: got %q and error %v, want the line 2 in the handler", got, err)
	}
	h := &Handler{Line: 2, Directory: "/etc/caddy/upstreams", App: shop, Service: web}
	ctx, cancel := caddy.NewContext(caddy.Context{Context: t.Context()})
	defer cancel()
	if err := h.Provision(ctx); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("Provision() of a handler of line 2: got error %v, want one that names the line", err)
	}
	if err := h.Cleanup(); err != nil {
		t.Errorf("Cleanup() after the refusal: %v", err)
	}
	if owner, entries := snapshot(); owner != nil || len(entries) != 0 {
		t.Errorf("table after the refusal: got an instance or %d services, want it empty", len(entries))
	}
}
