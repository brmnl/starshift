package ingress_test

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// segment is one directive of a Caddyfile as Caddy reads it: its words,
// and the directives of its block.
type segment struct {
	words []string
	block []segment
}

// words splits a Caddyfile into lines of words, by the rules of the lexer
// of Caddy: white space separates words, a word that starts with a quote
// or a backtick ends at the next one, a word that starts with "#" begins a
// comment, and a backslash before a line break joins two lines. It refuses
// a heredoc and a reference to an environment variable, which no generated
// file holds.
func words(text string) ([][]string, error) {
	var lines [][]string
	var line []string
	var word strings.Builder
	var quote rune
	comment, started := false, false
	end := func() {
		if started {
			line = append(line, word.String())
		}
		word.Reset()
		started = false
	}
	escaped := false
	for _, c := range text {
		if quote != 0 {
			switch {
			case escaped:
				escaped = false
				if c != quote {
					word.WriteByte('\\')
				}
				word.WriteRune(c)
			case c == '\\' && quote == '"':
				escaped = true
			case c == quote:
				quote = 0
				end()
			default:
				word.WriteRune(c)
			}
			continue
		}
		switch {
		case c == '\n':
			comment = false
			end()
			if len(line) > 0 {
				lines = append(lines, line)
				line = nil
			}
		case comment:
		case strings.ContainsRune(" \t\r\v\f\u0085\u00a0", c):
			end()
		case !started && c == '#':
			comment = true
		case !started && (c == '"' || c == '`'):
			quote, started = c, true
		case c == '\\':
			return nil, errors.New("a backslash outside a quoted word")
		default:
			started = true
			word.WriteRune(c)
			if held := word.String(); strings.HasPrefix(held, "<<") || strings.Contains(held, "{$") {
				return nil, errors.New("a heredoc or a reference to an environment variable")
			}
		}
	}
	if quote != 0 || started || len(line) > 0 {
		return nil, errors.New("the last line does not end")
	}
	return lines, nil
}

// segments returns the directives of a Caddyfile, each with its block.
func segments(text string) ([]segment, error) {
	lines, err := words(text)
	if err != nil {
		return nil, err
	}
	open := []*segment{{}}
	for _, line := range lines {
		last := line[len(line)-1]
		holder := open[len(open)-1]
		switch {
		case len(line) == 1 && last == "}":
			if len(open) == 1 {
				return nil, errors.New("a closing brace without its block")
			}
			open = open[:len(open)-1]
			parent := open[len(open)-1]
			parent.block = append(parent.block, *holder)
		case last == "{":
			open = append(open, &segment{words: line[:len(line)-1]})
		default:
			holder.block = append(holder.block, segment{words: line})
		}
	}
	if len(open) != 1 {
		return nil, errors.New("a block that does not end")
	}
	return open[0].block, nil
}

// s returns a directive of the given words, which one space separates.
func s(text string, block ...segment) segment {
	var split []string
	if text != "" {
		split = strings.Split(text, " ")
	}
	return segment{words: split, block: block}
}

// proxied returns the directives that forward a route to its service.
func proxied(app, service, strip, port string, connect, header time.Duration) []segment {
	transport := segment{words: []string{"transport", "http"}}
	if connect > 0 {
		transport.block = append(transport.block, s("dial_timeout "+connect.String()))
	}
	if header > 0 {
		transport.block = append(transport.block, s("response_header_timeout "+header.String()))
	}
	forward := []segment{
		s("starshift " + app + " " + service),
		s("reverse_proxy {starshift.upstream}:"+port, s("lb_try_duration 5s"), transport),
	}
	if strip != "" {
		forward = append([]segment{s("uri strip_prefix " + strip)}, forward...)
	}
	return forward
}

// quoted returns a text as a double-quoted scalar of YAML.
func quoted(tb testing.TB, text string) string {
	tb.Helper()
	encoded, err := json.Marshal(text)
	if err != nil {
		tb.Fatalf("quote %q: got error %v, want none", text, err)
	}
	return string(encoded)
}

// fuzzedRoute is the input of one run: what an operator writes about one
// route, and the names and settings that the generated files hold.
type fuzzedRoute struct {
	project, environment, service string
	host, path, other             string
	connect, header, level        string
	port                          uint16
	tls, redirect, strip, paths   bool
}

// text returns the configuration file of the route. A second service has
// a route of its own, whose part of the site file must stay as it is.
func (r fuzzedRoute) text(tb testing.TB) string {
	tb.Helper()
	q := func(text string) string { return quoted(tb, text) }
	route := "hosts: [" + q(r.host) + "], port: " + strconv.Itoa(int(r.port)) + ", timeouts: {connect: " + q(r.connect) + ", response_header: " + q(r.header) + "}"
	if r.paths {
		route += ", paths: [" + q(r.path) + ", " + q(r.other) + "], strip_prefix: " + strconv.FormatBool(r.strip)
	}
	if r.tls {
		route += ", tls: internal, redirect_to_https: " + strconv.FormatBool(r.redirect)
	} else {
		route += ", tls: \"off\""
	}
	return "version: 1\nproject: " + q(r.project) + "\nservers:\n  web-1: {host: 192.0.2.10}\n" +
		"environments:\n  " + q(r.environment) + ": {}\n" +
		"ingress: {log_level: " + q(r.level) + "}\n" +
		"services:\n  " + q(r.service) + ":\n    port: 3000\n    routes:\n      - {" + route + "}\n" +
		"  neighbour:\n    port: 8080\n    routes:\n      - {hosts: [neighbour.example.com], tls: \"off\"}\n"
}

// load returns the site and the settings of the ingress of a configuration,
// on the way that a deployment takes from the file to them. ok is false
// for a configuration that is not valid.
func load(tb testing.TB, folder, environment, text string) (site ingress.Site, settings ingress.Config, ok bool) {
	tb.Helper()
	file := filepath.Join(folder, "starshift.yaml")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: got error %v, want none", err)
	}
	loaded, err := config.Load(tb.Context(), config.Options{Dir: folder, Path: file, ToolVersion: "1.0.0"})
	if err != nil {
		return site, settings, false
	}
	effective, err := loaded.Resolve(environment, nil)
	if err != nil {
		return site, settings, false
	}
	inv, err := inventory.New(effective)
	if err != nil {
		tb.Fatalf("inventory: got error %v, want none", err)
	}
	settings, unsupported, err := ingress.ConfigOf(effective.Document)
	if err != nil || len(unsupported) > 0 {
		tb.Fatalf("ConfigOf: got the unsupported keys %q and error %v, want none", unsupported, err)
	}
	site = ingress.Site{Format: state.Format, Project: loaded.Project, Environment: inv.Environment, Services: map[string]ingress.Entry{}}
	for _, service := range inv.Services {
		container, err := definition.Build(definition.Request{
			Effective: effective, Inventory: inv, Service: service.Name, Server: "web-1",
			Image:   definition.Image{Reference: "app@sha256:" + strings.Repeat("0", 64)},
			Release: definition.Release{ID: "20270101-120000-0a1b2c3d", Version: "1"},
		})
		if err != nil {
			tb.Fatalf("definition of %s: got error %v, want none", service.Name, err)
		}
		wanted, err := deploy.DefinitionOf(container)
		if err != nil {
			tb.Fatalf("wanted state of %s: got error %v, want none", service.Name, err)
		}
		site.Services[service.Name] = ingress.Entry{Upstream: &ingress.Upstream{Port: wanted.Routes[0].Port}, Routes: wanted.Routes}
	}
	return site, settings, true
}

// wantedSite returns the directives of the site file of a valid route.
func (r fuzzedRoute) wantedSite(t *testing.T, httpsPublished int) []segment {
	t.Helper()
	duration := func(text string) time.Duration {
		d, err := time.ParseDuration(text)
		if err != nil {
			t.Fatalf("timeout %q: got the configuration accepted and error %v, want a duration", text, err)
		}
		return d
	}
	app, port := r.project+"-"+r.environment, strconv.Itoa(int(r.port))
	connect, header := duration(r.connect), duration(r.header)
	var body []segment
	if r.paths {
		prefixes := []string{r.path, r.other}
		slices.SortStableFunc(prefixes, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) })
		for i, prefix := range prefixes {
			matcher, strip := "@p"+strconv.Itoa(i), ""
			if r.strip {
				strip = prefix
			}
			body = append(body, s(matcher+" path "+prefix+" "+prefix+"/*"), s("handle "+matcher, proxied(app, r.service, strip, port, connect, header)...))
		}
		body = append(body, s("handle", s("respond 404")))
	} else {
		body = []segment{s("handle", proxied(app, r.service, "", port, connect, header)...)}
	}
	host := strings.ToLower(r.host)
	name := host
	if address, err := netip.ParseAddr(host); err == nil && address.Is6() {
		name = "[" + host + "]"
	}
	var own []segment
	if r.tls {
		own = append(own, s("https://"+name+":443", append([]segment{s("tls internal")}, body...)...))
		if r.redirect {
			target := "https://" + name
			if httpsPublished != 443 {
				target += ":" + strconv.Itoa(httpsPublished)
			}
			body = []segment{s("redir " + target + "{uri} 308")}
		}
	}
	own = append(own, s("http://"+name+":80", body...))
	neighbour := []segment{s("http://neighbour.example.com:80", s("handle", proxied(app, "neighbour", "", "8080", 3*time.Second, 0)...))}
	if host < "neighbour.example.com" {
		return append(own, neighbour...)
	}
	return append(neighbour, own...)
}

// wantedMain returns the directives of the main file.
func (r fuzzedRoute) wantedMain() []segment {
	options := []segment{
		s("persist_config off"), s("auto_https disable_redirects"), s("skip_install_trust"),
		s("servers", s("protocols h1 h2 h3"), s("strict_sni_host on"),
			s("timeouts", s("read_header 1m0s"), s("read_body_idle 1m0s"), s("write_idle 1m0s"), s("idle 5m0s")), s("max_header_size 16384")),
	}
	if r.level != "info" {
		options = append(options, s("log", s("level "+strings.ToUpper(r.level))))
	}
	options = append(options, s("order starshift before reverse_proxy"), s("starshift", s("line 1")))
	return []segment{s("", options...), s("import /etc/caddy/gen/7/sites/*.caddy"), s(":80", s("respond 421"))}
}

// compareSegments compares the directives of a generated file with the
// wanted ones. An empty list and no list are the same block.
func compareSegments(t *testing.T, what, text string, want []segment) {
	t.Helper()
	got, err := segments(text)
	if err != nil {
		t.Fatalf("%s: got a text that is no Caddyfile of plain words: %v\n%s", what, err, text)
	}
	var normal func(list []segment) []segment
	normal = func(list []segment) []segment {
		out := make([]segment, 0, len(list))
		for _, one := range list {
			out = append(out, segment{words: append([]string{}, one.words...), block: normal(one.block)})
		}
		return out
	}
	if !reflect.DeepEqual(normal(got), normal(want)) {
		t.Fatalf("%s: a value left its field:\n got %q\nwant %q\nin the text\n%s", what, got, want, text)
	}
}

// FuzzSiteFile checks the generation of the ingress configuration on the
// whole way from the configuration file: for every route that the
// validation accepts, the generated main file and site file, read by the
// rules of the lexer of Caddy, hold exactly the directives of the route,
// each value as one word in its place, and the directives of another
// service beside them.
//
// Spec: SEC-017, SEC-032
func FuzzSiteFile(f *testing.F) {
	type seed struct {
		project, environment, service, host, path, other, connect, header, level string
		port                                                                     uint16
		flags                                                                    uint8
	}
	valid := seed{"shop", "production", "web", "shop.example.com", "/api", "/api/v2", "3s", "1m30s", "info", 8080, 0}
	with := func(change func(s *seed)) seed {
		changed := valid
		change(&changed)
		return changed
	}
	seeds := []seed{valid}
	for flags := range uint8(16) {
		seeds = append(seeds, with(func(s *seed) { s.flags = flags }))
	}
	for _, hostile := range []string{
		"a b", "a {", "a}", "}\n:80 {\n\trespond pwned\n}\n", "{env.HOME}", "{$HOME}", "\"a", "`a`", "#a", "a\\", "<<END", "a\n\tadmin :2019", "a,b", "*", "", "-a", "\u00a0", "import", "{file./etc/passwd}",
	} {
		seeds = append(seeds,
			with(func(s *seed) { s.project = hostile }), with(func(s *seed) { s.environment = hostile }), with(func(s *seed) { s.service = hostile }),
			with(func(s *seed) { s.host = hostile }), with(func(s *seed) { s.level = hostile }),
			with(func(s *seed) { s.connect = hostile }), with(func(s *seed) { s.header = hostile }),
			with(func(s *seed) { s.path, s.flags = "/"+hostile, 15 }), with(func(s *seed) { s.other, s.flags = "/a/"+hostile, 9 }),
		)
	}
	seeds = append(seeds,
		with(func(s *seed) { s.host = "2001:db8::1" }), with(func(s *seed) { s.host = "::ffff:192.0.2.1" }), with(func(s *seed) { s.host = "192.0.2.1" }),
		with(func(s *seed) { s.host = "SHOP.Example.com" }), with(func(s *seed) { s.level = "debug" }), with(func(s *seed) { s.port = 0 }),
		with(func(s *seed) { s.path, s.other, s.flags = "/..", "/~a/.b", 15 }), with(func(s *seed) { s.header = "0s" }), with(func(s *seed) { s.connect = "100ms" }),
	)
	for _, s := range seeds {
		f.Add(s.project, s.environment, s.service, s.host, s.path, s.other, s.connect, s.header, s.level, s.port, s.flags)
	}
	folder := f.TempDir()
	route := fuzzedRoute{
		project: valid.project, environment: valid.environment, service: valid.service, host: valid.host, path: valid.path, other: valid.other,
		connect: valid.connect, header: valid.header, level: valid.level, port: valid.port, paths: true,
	}
	if _, _, ok := load(f, folder, valid.environment, route.text(f)); !ok {
		f.Fatalf("configuration of the first seed: got it refused, want it accepted, so that the test generates files\n%s", route.text(f))
	}
	f.Fuzz(func(t *testing.T, project, environment, service, host, path, other, connect, header, level string, port uint16, flags uint8) {
		route := fuzzedRoute{
			project: project, environment: environment, service: service, host: host, path: path, other: other,
			connect: connect, header: header, level: level, port: port,
			tls: flags&1 != 0, redirect: flags&2 != 0, strip: flags&4 != 0, paths: flags&8 != 0,
		}
		site, settings, ok := load(t, folder, environment, route.text(t))
		if !ok {
			return
		}
		if strings.EqualFold(host, "neighbour.example.com") || service == "neighbour" {
			// The two services share one host name or are one.
			return
		}
		published := 443 + int(flags>>4)
		text := ingress.SiteFile(7, site, published, false)
		if first, _, _ := strings.Cut(text, "\n"); first != "# starshift generation 7; "+project+" "+environment {
			t.Fatalf("first line of the site file: got %q, want the generation, the project and the environment", first)
		}
		compareSegments(t, "site file", text, route.wantedSite(t, published))

		operation := strings.Repeat("0a", 16)
		main := ingress.MainFile(7, ingress.Settings{Operation: operation, HTTP3: settings.HTTP3, LogLevel: settings.LogLevel})
		if first, _, _ := strings.Cut(main, "\n"); first != "# starshift generation 7; operation "+operation+"; manual changes are overwritten" {
			t.Fatalf("first line of the main file: got %q, want the generation and the operation", first)
		}
		compareSegments(t, "main file", main, route.wantedMain())
	})
}
