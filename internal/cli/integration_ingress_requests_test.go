//go:build integration

package cli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// The host names of the second project: one with the defaults and a limit
// for the start of a response, one that is served over HTTP as well and
// whose log entries are reduced, and one without an access log.
const (
	deskHost  = "desk.test"
	plainHost = "plain.desk.test"
	quietHost = "quiet.desk.test"
)

// secondSite returns the folder of the second project, desk: the service
// web, with the routes of the test or without one, on the first server. The
// first project has a service of the same name.
func (p *webProject) secondSite(t *testing.T, routed bool) *site {
	t.Helper()
	server := p.servers[0]
	var b strings.Builder
	fmt.Fprintf(&b, "version: 1\nproject: desk\nregistry:\n  server: %s\nimage: shop/app\nservers:\n  web1:\n    host: %s\n    user: %s\n    port: %d\n    platform: linux/%s\n    identity:\n      file: %s\n",
		p.registry.Address, server.Address, server.Account, server.Port, runtime.GOARCH, server.IdentityFile)
	b.WriteString("services:\n  web:\n    servers: [web1]\n    port: 8080\n    stop_timeout: 2s\n")
	if routed {
		b.WriteString("    health:\n      path: /ready\n    routes:\n" +
			"      - hosts: [" + deskHost + "]\n        tls: internal\n        timeouts: {response_header: 5s}\n" +
			"      - hosts: [" + plainHost + "]\n        tls: internal\n        redirect_to_https: false\n" +
			"        access_log: {request_headers: [User-Agent, Referer], mask_client_address: true, redact_query: true}\n" +
			"      - hosts: [" + quietHost + "]\n        tls: internal\n        access_log: false\n")
	}
	s := newSite(t, map[string]string{"starshift.yaml": b.String(), ".starshift/known_hosts": p.known}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	return s
}

// An answer of the service web of desk to a request for /echo: what it received.
type echoed struct {
	status  int
	release string
	local   string
	elapsed time.Duration
	Host    string      `json:"host"`
	Headers http.Header `json:"headers"`
}

// ask sends a request with headers to the ingress of the first server,
// for a host name, over HTTP or HTTPS, on a connection of its own. local
// is the address from which the connection came.
func (p *webProject) ask(ctx context.Context, t *testing.T, scheme, host, path string, header map[string]string) echoed {
	t.Helper()
	port := map[string]string{"http": "80", "https": "443"}[scheme]
	var answer echoed
	transport := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // The test has no trust store with the root of the internal certificate authority.
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 5 * time.Second}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(p.addresses[0], port))
			if err == nil {
				answer.local, _, _ = net.SplitHostPort(conn.LocalAddr().String())
			}
			return conn, err
		},
	}
	client := &http.Client{Timeout: time.Minute, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+host+path, nil)
	if err != nil {
		t.Fatalf("create a request: got error %v, want none", err)
	}
	for name, value := range header {
		request.Header.Set(name, value)
	}
	began := time.Now()
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("request for %s://%s%s: got %v, want an answer", scheme, host, path, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	answer.status, answer.release, answer.elapsed = response.StatusCode, response.Header.Get(releaseHeader), time.Since(began)
	if err != nil {
		t.Fatalf("answer for %s://%s%s: got %v after %s, want it complete", scheme, host, path, err, answer.elapsed)
	}
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &answer); err != nil {
			t.Fatalf("answer for %s://%s%s: got %q, want what the service received", scheme, host, path, body)
		}
	}
	return answer
}

// accessLog returns the entries of the access log of the ingress of a
// server for a path, each with its text.
func accessLog(ctx context.Context, t *testing.T, server *testserver.Server, path string) []string {
	t.Helper()
	stdout, stderr := server.ExecInput(ctx, t, "", "docker", "logs", "starshift-ingress")
	return slices.DeleteFunc(strings.Split(stdout+stderr, "\n"), func(line string) bool {
		return !strings.Contains(line, `"http.log.access`) || !strings.Contains(line, path)
	})
}

// firewallCounters matches the counters of a chain in the output of
// iptables-save.
var firewallCounters = regexp.MustCompile(` \[\d+:\d+\]$`)

// firewall returns the rules of both address families of a server, each
// with the name of its table.
func firewall(ctx context.Context, t *testing.T, server *testserver.Server) []string {
	t.Helper()
	var rules []string
	for _, program := range []string{"iptables-save", "ip6tables-save"} {
		table := ""
		for _, line := range strings.Split(server.Exec(ctx, t, program), "\n") {
			switch {
			case strings.HasPrefix(line, "*"):
				table = line
			case line != "" && line != "COMMIT" && !strings.HasPrefix(line, "#"):
				rules = append(rules, program+" "+table+" "+firewallCounters.ReplaceAllString(line, ""))
			}
		}
	}
	return rules
}

// unpublished deploys a project to the second server whose configuration
// keeps the ports of the ingress from the server. The containers and the
// ingress that the server held are removed before, so that the deployment
// creates the ingress.
//
// Case NET-009-3, with an application service without a route in the place
// of a stateful one.
//
// Spec: NET-009, ING-005
func (p *webProject) unpublished(ctx context.Context, t *testing.T, deploy func(t *testing.T, s *site, version string)) {
	t.Helper()
	second := p.servers[1]
	second.Exec(ctx, t, "bash", "-c", "docker container ls --all --quiet | xargs --no-run-if-empty docker container rm --force && docker volume ls --quiet | xargs --no-run-if-empty docker volume rm && docker network prune --force && rm -rf /var/lib/starshift/ingress /var/lib/starshift/projects/shop")
	configuration := strings.ReplaceAll(p.configuration(webShape{servers: []string{"web2"}, more: "  cache:\n    image: " + p.registry.Address + "/shop/app:stream\n    servers: [web2]\n    port: 8080\n    stop_timeout: 2s\n" +
		"ingress:\n  image: " + p.registry.Address + "/starshift-ingress@" + p.ingressDigest + "\n  publish: false\n"}), "project: shop\n", "project: inner\n")
	s := newSite(t, map[string]string{"starshift.yaml": configuration, ".starshift/known_hosts": p.known}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	deploy(t, s, "v1")

	if ports := strings.TrimSpace(second.Docker(ctx, t, "container", "port", "starshift-ingress")); ports != "" {
		t.Errorf("published ports of the ingress container: got %q, want none", ports)
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	if conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(p.addresses[1], "80")); err == nil {
		_ = conn.Close()
		t.Errorf("port 80 of the server: got a connection, want none")
	}
	addresses := strings.Fields(second.Docker(ctx, t, "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", "starshift-ingress"))
	for service, want := range map[string]int{"web": 1, "cache": 0} {
		container := strings.TrimSpace(second.Docker(ctx, t, "container", "ls", "--quiet", "--filter", "label=dev.starshift.service="+service))
		connected := 0
		for _, address := range addresses {
			if _, ok := inNetworkOf(ctx, t, second, container, `timeout 3 bash -c "exec 3<>/dev/tcp/`+address+`/80"`); ok {
				connected++
			}
		}
		if connected != want || len(addresses) != 2 {
			t.Errorf("port 80 of the ingress container at %q from the container of %s: got %d connections, want %d: the ingress shares a network with services with a route alone", addresses, service, connected, want)
		}
	}
}

// secondProject deploys a second project to the first server, whose
// ingress serves the first one. It checks what the deployment changes on
// the server and at the ingress, what a service receives of a request,
// and what the access log holds of it.
//
// Cases NET-005-1, NET-005-4, NET-006-1, NET-026-1 and NET-033-1, the
// last one with rules of the test in the place of those of a front end;
// TLS-014-2, TLS-016-1, TLS-025-1, TLS-025-2 with a shorter stream,
// TLS-028-1 and TLS-029-1 and -2 without "ingress logs", TLS-028-2 and
// TLS-030-1; NET-012-1 and NET-012-8.
//
// Spec: NET-005, NET-006, NET-012, NET-026, NET-033, TLS-014, TLS-016, TLS-025, TLS-028, TLS-029, TLS-030
func (p *webProject) secondProject(ctx context.Context, t *testing.T, deploy func(t *testing.T, s *site, version string), status func(t *testing.T) result) {
	t.Helper()
	first := p.servers[0]
	identity := func() string {
		return strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", "{{.Id}} {{.State.StartedAt}} {{json .NetworkSettings.Ports}}", "starshift-ingress"))
	}
	route := func() string {
		text, ok := inNetworkOf(ctx, t, first, "starshift-ingress", "cat /proc/net/route")
		for _, line := range strings.Split(text, "\n") {
			if fields := strings.Fields(line); ok && len(fields) > 3 && fields[1] == "00000000" {
				return fields[0] + " " + fields[2]
			}
		}
		t.Fatalf("routes of the ingress container: got %q, want a default route", text)
		return ""
	}
	attached := func() bool {
		return strings.Contains(first.Docker(ctx, t, "container", "inspect", "--format", "{{range $name, $ := .NetworkSettings.Networks}}[{{$name}}]{{end}}", "starshift-ingress"), "[desk-default-ingress]")
	}
	const settings = "cat /proc/sys/net/ipv4/ip_forward /proc/sys/net/ipv6/conf/all/forwarding /proc/sys/net/ipv6/conf/all/accept_ra; cat /etc/docker/daemon.json 2>/dev/null || echo no configuration file"

	// What whoever operates the server has set up.
	first.Exec(ctx, t, "iptables", "--append", "INPUT", "--protocol", "tcp", "--dport", "6379", "--jump", "DROP")
	first.Exec(ctx, t, "iptables", "--append", "DOCKER-USER", "--protocol", "tcp", "--dport", "6380", "--jump", "DROP")
	rules, configured := firewall(ctx, t, first), first.Exec(ctx, t, "bash", "-c", settings)
	container, way := identity(), route()
	if attached() {
		t.Fatalf("networks of the ingress container: got the one of desk before its first deployment, want none")
	}
	// The version of shop that an earlier test left in place.
	_, serving, err := p.request(ctx, &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}, 0, webHost)
	if err != nil || serving == "" {
		t.Fatalf("request for %s before the deployment of desk: got the version %q and the error %v, want a version", webHost, serving, err)
	}
	routed := p.secondSite(t, true)
	deploy(t, routed, "v1")

	t.Run("ingress_container", func(t *testing.T) {
		if got := identity(); got != container {
			t.Errorf("identifier, start time and ports of the ingress container: got %s, want them as before, %s", got, container)
		}
		if got := route(); got != way {
			t.Errorf("default route of the ingress container: got %q, want it as before, %q", got, way)
		}
		if !attached() {
			t.Errorf("networks of the ingress container: got none of desk, want its ingress network")
		}
		if got, ok := inNetworkOf(ctx, t, first, "starshift-ingress", "cat /proc/sys/net/ipv4/ip_forward /proc/sys/net/ipv6/conf/all/forwarding"); !ok || got != "0\n0" {
			t.Errorf("forwarding in the ingress container: got %q, want 0 for both address families", got)
		}
		if got := strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", `{{.HostConfig.LogConfig.Type}} {{index .HostConfig.LogConfig.Config "max-size"}} {{index .HostConfig.LogConfig.Config "max-file"}}`, "starshift-ingress")); got != "local 20971520 5" {
			t.Errorf("log driver of the ingress container: got %q, want local with 20 MiB and 5 files", got)
		}
	})
	// The name web resolves to a container of each project from the
	// ingress container. Every request reaches the one of its host name.
	t.Run("equal_service_names", func(t *testing.T) {
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		for range 20 {
			if got := p.ask(ctx, t, "https", deskHost, "/echo", nil); got.status != http.StatusOK || got.release != "v1" {
				t.Errorf("request for %s: got the status %d from the version %q, want 200 from v1 of desk", deskHost, got.status, got.release)
			}
			if status, release, err := p.request(ctx, client, 0, webHost); err != nil || status != http.StatusOK || release != serving {
				t.Errorf("request for %s: got the status %d from the version %q and the error %v, want 200 from %s of shop", webHost, status, release, err, serving)
			}
		}
	})
	t.Run("server", func(t *testing.T) {
		after := firewall(ctx, t, first)
		for _, rule := range rules {
			if !slices.Contains(after, rule) {
				t.Errorf("rules after the deployment: %q is gone, want it kept", rule)
			}
		}
		// The engine adds rules for the bridges of the new networks.
		added := 0
		for _, rule := range after {
			if slices.Contains(rules, rule) {
				continue
			}
			added++
			if !strings.Contains(rule, " br-") && !strings.Contains(rule, " DOCKER") {
				t.Errorf("rules after the deployment: got the new rule %q, want only those of the engine for its networks", rule)
			}
		}
		if added == 0 {
			t.Errorf("rules after the deployment: got none for the new networks, want those of the engine, so that the comparison shows something")
		}
		if got := first.Exec(ctx, t, "bash", "-c", settings); got != configured {
			t.Errorf("settings of the kernel and configuration of the engine: got %q, want them as before, %q", got, configured)
		}
		addresses := strings.Fields(first.Docker(ctx, t, "network", "inspect", "--format", "{{range .Containers}}{{.IPv4Address}}|{{.IPv6Address}} {{end}}", "desk-default-default"))
		if len(addresses) != 1 || strings.HasPrefix(addresses[0], "|") || strings.HasSuffix(addresses[0], "|") {
			t.Errorf("addresses on the default network of desk: got %q, want one container with an IPv4 and an IPv6 address", addresses)
		}
	})
	t.Run("forwarded_headers", func(t *testing.T) {
		forged := map[string]string{"X-Forwarded-For": "10.0.0.1", "X-Forwarded-Proto": "http", "X-Forwarded-Host": "forged.test"}
		got := p.ask(ctx, t, "https", deskHost, "/echo", forged)
		for name, want := range map[string]string{"X-Forwarded-For": got.local, "X-Forwarded-Proto": "https", "X-Forwarded-Host": deskHost} {
			if values := got.Headers.Values(name); got.status != http.StatusOK || got.Host != deskHost || !slices.Equal(values, []string{want}) {
				t.Errorf("request with forged headers: got the status %d, the host name %q and %s %q, want 200, %q and %q alone", got.status, got.Host, name, values, deskHost, want)
			}
		}
	})
	t.Run("without_a_redirect", func(t *testing.T) {
		for scheme, want := range map[string]int{"http": http.StatusOK, "https": http.StatusOK} {
			if got := p.ask(ctx, t, scheme, plainHost, "/echo", nil); got.status != want || got.Headers.Get("X-Forwarded-Proto") != scheme {
				t.Errorf("request for %s over %s: got the status %d and the scheme %q, want %d from the service", plainHost, scheme, got.status, got.Headers.Get("X-Forwarded-Proto"), want)
			}
		}
		if got := p.ask(ctx, t, "http", deskHost, "/echo", nil); got.status != http.StatusPermanentRedirect {
			t.Errorf("request for %s over http: got the status %d, want 308", deskHost, got.status)
		}
	})
	t.Run("start_of_a_response", func(t *testing.T) {
		if got := p.ask(ctx, t, "https", deskHost, "/echo?wait=15s", nil); got.status != http.StatusGatewayTimeout || got.elapsed < 4*time.Second || got.elapsed > 12*time.Second {
			t.Errorf("response that begins after 15s: got the status %d after %s, want 504 after about 5s", got.status, got.elapsed)
		}
		if got := p.ask(ctx, t, "https", deskHost, "/echo?wait=1s&stream=8s", nil); got.status != http.StatusOK || got.elapsed < 8*time.Second {
			t.Errorf("response that begins after 1s and takes 8s: got the status %d after %s, want 200 and the whole response", got.status, got.elapsed)
		}
		if got := p.ask(ctx, t, "https", plainHost, "/echo?wait=8s", nil); got.status != http.StatusOK {
			t.Errorf("response of a route without a limit that begins after 8s: got the status %d, want 200", got.status)
		}
	})
	t.Run("access_log", func(t *testing.T) {
		header := map[string]string{"Authorization": "Bearer abc", "Cookie": "session=secret", "User-Agent": "the-agent"}
		entries := func(path string) []string {
			for range 50 {
				if found := accessLog(ctx, t, first, path); len(found) > 0 {
					return found
				}
				time.Sleep(200 * time.Millisecond)
			}
			return nil
		}
		parse := func(text string) (service string, request map[string]any) {
			var entry map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &entry); err != nil {
				t.Fatalf("entry of the access log: got %q, want JSON", text)
			}
			request, _ = entry["request"].(map[string]any)
			return fmt.Sprintf("%v %v %v %v", entry["project"], entry["environment"], entry["service"], entry["status"]), request
		}
		// The entry of the quiet host name would come before this one.
		p.ask(ctx, t, "https", quietHost, "/echo/quiet", header)
		sent := p.ask(ctx, t, "https", deskHost, "/echo/full?token=xyz", header)
		p.ask(ctx, t, "https", plainHost, "/echo/reduced?token=xyz", header)

		full := entries("/echo/full")
		if len(full) != 1 {
			t.Fatalf("access log of %s: got %q, want one entry", deskHost, full)
		}
		service, request := parse(full[0])
		if service != "desk default web 200" || request["host"] != deskHost || request["method"] != http.MethodGet || request["uri"] != "/echo/full?token=xyz" || request["remote_ip"] != sent.local {
			t.Errorf("entry of %s: got %s and %v, want the service, the status 200, the request and the address %s", deskHost, service, request, sent.local)
		}
		reduced := entries("/echo/reduced")
		if len(reduced) != 1 {
			t.Fatalf("access log of %s: got %q, want one entry", plainHost, reduced)
		}
		_, request = parse(reduced[0])
		masked := sent.local[:strings.LastIndex(sent.local, ".")] + ".0"
		if request["remote_ip"] != masked || strings.Contains(reduced[0], "xyz") || strings.Contains(reduced[0], `"`+sent.local+`"`) || !strings.Contains(reduced[0], "the-agent") {
			t.Errorf("entry of %s: got %s, want the address %s, the user agent and no query", plainHost, reduced[0], masked)
		}
		for _, entry := range []string{full[0], reduced[0]} {
			if strings.Contains(entry, "Bearer") || strings.Contains(entry, "session=") {
				t.Errorf("entry of the access log: got %s, want no credentials", entry)
			}
		}
		if strings.Contains(full[0], "the-agent") {
			t.Errorf("entry of %s: got %s, want no header by default", deskHost, full[0])
		}
		if quiet := accessLog(ctx, t, first, "/echo/quiet"); len(quiet) != 0 {
			t.Errorf("access log of %s: got %q, want none", quietHost, quiet)
		}
	})
	t.Run("host_names_of_both_projects", func(t *testing.T) {
		hosts := map[string][]string{}
		for _, project := range ingressShown(t, status(t)).Projects {
			hosts[project.Project] = project.Hosts
		}
		if len(hosts) != 2 || !slices.Contains(hosts["shop"], webHost) || !slices.Contains(hosts["desk"], deskHost) {
			t.Errorf("ingress status: got the host names %v, want those of shop and of desk", hosts)
		}
	})
	t.Run("release_without_a_route", func(t *testing.T) {
		deploy(t, p.secondSite(t, false), "v2")
		if !attached() {
			t.Errorf("networks of the ingress container: got none of desk after its routes are gone, want its ingress network still")
		}
		if got := identity(); got != container {
			t.Errorf("identifier, start time and ports of the ingress container: got %s, want them as before, %s", got, container)
		}
	})
}

// ingressLogs reads the log of the ingress of the first server with the
// command "ingress logs": its last lines, and the entries of a request
// that arrives while the log is followed.
//
// Cases ING-045-1 and ING-045-2.
//
// Spec: ING-045
func (p *webProject) ingressLogs(ctx context.Context, t *testing.T, logs func(t *testing.T, args ...string) result) {
	t.Helper()
	got := logs(t, "--tail", "20")
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("ingress logs --tail 20: got %d lines, want 20\nstandard error:\n%s", len(lines), got.stderr)
	}
	for _, line := range lines {
		rest, found := strings.CutPrefix(line, "web1 | ")
		stamp, entry, _ := strings.Cut(rest, " ")
		if _, err := time.Parse(time.RFC3339Nano, stamp); !found || err != nil || !strings.HasPrefix(entry, "{") {
			t.Errorf("line: got %q, want the server, the timestamp of the engine and an entry of Caddy", line)
		}
	}

	// The limit of --timeout is the intended end of a followed log.
	var status int
	var failed error
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		time.Sleep(4 * time.Second)
		status, _, failed = p.request(ctx, client, 0, webHost)
	}()
	got = logs(t, "--tail", "0", "--follow", "--timeout", "8s")
	<-sent
	if failed != nil || status != http.StatusOK {
		t.Fatalf("request while the log is followed: got the status %d and the error %v, want 200", status, failed)
	}
	if !slices.ContainsFunc(strings.Split(got.stdout, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "web1 | ") && strings.Contains(line, `"http.log.access`) && strings.Contains(line, `"`+webHost+`"`)
	}) {
		t.Errorf("ingress logs --follow: got %q, want the access log entry of the request\nstandard error:\n%s", got.stdout, got.stderr)
	}
}

// shownIngress is the part of the document of "ingress status" that the
// tests read of a server.
type shownIngress struct {
	State observedState `json:"state"`
	Image struct {
		Digest         string             `json:"digest"`
		Latest         string             `json:"latest_digest"`
		CaddyVersion   string             `json:"caddy_version"`
		FurtherModules []ingressComponent `json:"further_modules"`
	} `json:"image"`
	Bindings   []string         `json:"bindings"`
	Settings   []ingressSetting `json:"settings"`
	Projects   []ingressHosts   `json:"projects"`
	Routes     []ingressRoute   `json:"routes"`
	Findings   []findingEntry   `json:"findings"`
	Unobserved []string         `json:"unobserved"`
}

// ingressShown returns the one server of the document of a run.
func ingressShown(t *testing.T, got result) shownIngress {
	t.Helper()
	var doc struct {
		Servers []shownIngress `json:"servers"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil || len(doc.Servers) != 1 {
		t.Fatalf("ingress status: got %q and the error %v, want the document with one server", got.stdout, err)
	}
	return doc.Servers[0]
}

// ingressStatus reads the state of the ingress of the first server, which
// holds the routes of one of two projects, with the command "ingress status", while it runs and
// while its container is stopped. The command changes neither.
//
// Cases ING-040-1 and ING-040-2.
//
// Spec: ING-040
func (p *webProject) ingressStatus(ctx context.Context, t *testing.T, recorded string, status func(t *testing.T, wantClass exit.Class) result) {
	t.Helper()
	read := func(wantClass exit.Class) shownIngress {
		t.Helper()
		return ingressShown(t, status(t, wantClass))
	}
	first := p.servers[0]
	shown := read(exit.Success)
	_, digest, _ := strings.Cut(recorded, "@")
	if shown.State != ingressRunning || shown.Image.Digest != digest || len(shown.Bindings) != 6 || len(shown.Settings) == 0 || len(shown.Unobserved) != 0 {
		t.Errorf("ingress: got %+v, want it running with the digest %s, six bindings and its settings", shown, digest)
	}
	// An earlier test moved the tag of the line to a newer image.
	update := slices.ContainsFunc(shown.Findings, func(f findingEntry) bool { return f.ID == "ing.image_update_available" })
	if shown.Image.Latest == digest || !strings.HasPrefix(shown.Image.Latest, "sha256:") || !update || shown.Image.CaddyVersion == "unknown" || len(shown.Image.FurtherModules) != 0 {
		t.Errorf("image: got %+v and the findings %+v, want the newer digest of the tag of the line with its finding, the version of Caddy and no further module", shown.Image, shown.Findings)
	}
	// The project desk has withdrawn its routes.
	if len(shown.Projects) != 1 || shown.Projects[0].Project != "shop" || !slices.Contains(shown.Projects[0].Hosts, webHost) {
		t.Errorf("host names: got %+v, want those of shop alone", shown.Projects)
	}
	alias := pointerOf(ctx, t, first)
	if !slices.ContainsFunc(shown.Routes, func(route ingressRoute) bool {
		return route.Service == "web" && slices.Contains(route.Hosts, webHost) && route.State == routeActive && route.Alias != nil && *route.Alias == alias && route.Container != nil && *route.Container == "shop-default-"+alias
	}) {
		t.Errorf("routes: got %+v, want that of web to the container shop-default-%s", shown.Routes, alias)
	}

	first.Docker(ctx, t, "container", "stop", "starshift-ingress")
	shown = read(exit.ProblemsFound)
	if shown.State != ingressStopped || !slices.ContainsFunc(shown.Findings, func(f findingEntry) bool { return f.ID == "ing.not_running" }) {
		t.Errorf("ingress whose container is stopped: got the state %q and the findings %+v, want not running and ing.not_running", shown.State, shown.Findings)
	}
	if got := strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", "{{.State.Status}}", "starshift-ingress")); got != "exited" {
		t.Errorf("container after ingress status: got the state %q, want it still exited", got)
	}
	first.Docker(ctx, t, "container", "start", "starshift-ingress")
}
