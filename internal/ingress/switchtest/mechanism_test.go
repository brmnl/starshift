//go:build integration

package switchtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// mechanism is the way in which a traffic switch changes the upstream of a
// route. The reload is the mechanism of docs/design/ingress.md, section 4;
// the others are measured for comparison with it.
type mechanism string

const (
	// byReload loads a new generation with "caddy reload".
	byReload mechanism = "reload"
	// byDelayedReload is the reload, with the options shutdown_delay and
	// grace_period in the global section of every generation.
	byDelayedReload mechanism = "reload-delay"
	// byAdmin changes the dial address of the upstream of a route through
	// the configuration path of the admin endpoint. The stored configuration
	// is not changed, so the variant measures the request and nothing else.
	byAdmin mechanism = "admin"
	// byFile gives every route an upstream address with a placeholder that
	// Caddy reads from a file for each request. A switch replaces that file
	// by a rename and loads nothing.
	byFile mechanism = "file"
	// byRelay puts a second instance of Caddy in front of the ingress. The
	// second instance holds the connections of the clients, is never
	// reloaded, and tries a request again that the reloaded instance did not
	// answer, by the rules that Caddy applies without further settings: GET
	// requests only.
	byRelay mechanism = "relay"
	// byRelayAll is byRelay with a second instance that buffers the body of
	// a request and also tries POST requests again.
	byRelayAll mechanism = "relay-post"
	// byModule runs the image of the ingress with the switch module of the
	// folder caddy. A switch replaces the pointer file of a site by a rename
	// and asks the module to load it; the module admits each request to the
	// current container and answers exactly whether the former one still
	// serves a request (ING-030, ING-032, ING-049). Nothing is reloaded.
	byModule mechanism = "module"
)

const (
	// pointerDir is the directory of the configuration that holds one file
	// for each site of the mechanism byFile: the upstream alias of the site
	// and a line feed.
	pointerDir = "upstreams"
	// frontFile is the configuration of the second instance of the
	// mechanisms byRelay and byRelayAll.
	frontFile = "front.caddy"
	// relayPort is the port on which the ingress listens for the second
	// instance.
	relayPort = 8081
	// relayTry is the time for which the second instance tries a request
	// again, and relayBuffer the size up to which it buffers the body of a
	// request so that it can send the request again.
	relayTry    = "5s"
	relayBuffer = "64KiB"
	// shutdownDelay and gracePeriod are the options of byDelayedReload. The
	// grace period is longer than the slowest response of the load.
	shutdownDelay = "2s"
	gracePeriod   = "15s"

	// envImage names the image of the ingress for the mechanism byModule.
	// The image must exist on the Docker Engine of the test. Without the
	// variable the harness builds moduleImage from moduleDir: the build
	// cache of Docker makes a repeated build short, and the image is kept
	// for later runs.
	envImage    = "STARSHIFT_SWITCHTEST_IMAGE"
	moduleImage = "starshift-ingress:local"
	moduleDir   = "../../../caddy"
	// buildTimeout is the time in which the image must be built. The first
	// build downloads the base images and the modules of Caddy.
	buildTimeout = 20 * time.Minute
	// moduleApp is the application of the sites for the switch module: the
	// pointer file of a site is upstreams/switchtest/<name>.
	moduleApp = "switchtest"
	// moduleLine is the line of the switch module that the generations
	// name.
	moduleLine = 1
	// loadTimeout is the time in which the module must confirm a switch
	// (ING-030), and idleWait the longest wait of one question whether a
	// container is idle.
	loadTimeout = 60 * time.Second
	idleWait    = 5 * time.Second
)

// mechanisms lists the values of the variable that selects the mechanism.
func mechanisms() []mechanism {
	return []mechanism{byReload, byDelayedReload, byAdmin, byFile, byRelay, byRelayAll, byModule}
}

// String describes the switch of the mechanism for the result.
func (m mechanism) String() string {
	switch m {
	case byDelayedReload:
		return fmt.Sprintf("a reload with shutdown_delay %s and grace_period %s", shutdownDelay, gracePeriod)
	case byAdmin:
		return "a change of the dial address through the admin endpoint"
	case byFile:
		return "the rename of a file that holds the upstream address"
	case byRelay:
		return "a reload behind a second instance that tries GET requests again"
	case byRelayAll:
		return "a reload behind a second instance that tries GET and POST requests again"
	case byModule:
		return "the replacement of a pointer file and its load by the switch module"
	default:
		return "a reload"
	}
}

// relayed reports whether a second instance stands in front of the ingress.
func (m mechanism) relayed() bool {
	return m == byRelay || m == byRelayAll
}

// options returns the options that the mechanism adds to the global section
// of every generation.
func (m mechanism) options() []string {
	switch m {
	case byDelayedReload:
		return []string{"shutdown_delay " + shutdownDelay, "grace_period " + gracePeriod}
	case byModule:
		// The place of the handler and the line of the module, as the main
		// file of docs/design/ingress.md, section 2, names them.
		return []string{"order starshift before reverse_proxy", fmt.Sprintf("starshift {\n\t\tline %d\n\t}", moduleLine)}
	default:
		return nil
	}
}

// pointerPath returns the path, in the ingress container, of the file that
// holds the upstream alias of a site.
func pointerPath(name string) string {
	return configDir + "/" + pointerDir + "/" + name
}

// siteText returns the site file of one site in generation n. It follows
// the outline of docs/design/ingress.md, section 2, with the certificate of
// the harness, except where the mechanism needs another form.
func (s *server) siteText(n int, entry site) string {
	heading := fmt.Sprintf("# starshift generation %d; %s switchtest\n", n, entry.name)
	switch {
	case s.mechanism.relayed():
		// The second instance holds the certificate. The ingress serves
		// the host name without TLS on a port of its own.
		return heading + fmt.Sprintf("http://%s:%d {\n\treverse_proxy %s\n}\n", entry.host, relayPort, entry.upstream)
	case s.mechanism == byFile || entry.fromFile:
		// The file holds the alias and the site file the port: the adapter
		// gives an address without a port the port 80 (F-320).
		return heading + fmt.Sprintf("%s {\n\ttls %s/tls/cert.pem %s/tls/key.pem\n\treverse_proxy {file.%s}:%d\n}\n",
			entry.host, configDir, configDir, pointerPath(entry.name), appPort)
	case s.mechanism == byModule:
		// The module admits the request and names the container of the
		// admission. The pointer file holds the alias and the site file
		// the port.
		return heading + fmt.Sprintf("%s {\n\ttls %s/tls/cert.pem %s/tls/key.pem\n\tstarshift %s %s\n\treverse_proxy {starshift.upstream}:%d\n}\n",
			entry.host, configDir, configDir, moduleApp, entry.name, appPort)
	default:
		return heading + fmt.Sprintf("%s {\n\ttls %s/tls/cert.pem %s/tls/key.pem\n\treverse_proxy %s\n}\n",
			entry.host, configDir, configDir, entry.upstream)
	}
}

// change makes the given sites what the ingress serves, by the mechanism of
// the run, and returns the reported time of the switch. Sites that the
// ingress does not serve yet are added by a reload with every mechanism.
func (s *server) change(ctx context.Context, sites []site) (time.Time, error) {
	served := len(sites) == len(s.sites)
	for i := range sites {
		served = served && sites[i].name == s.sites[i].name && sites[i].host == s.sites[i].host
	}
	switch {
	case s.mechanism == byFile:
		for i, entry := range sites {
			if served && entry.upstream == s.sites[i].upstream {
				continue
			}
			if err := s.point(entry); err != nil {
				return time.Time{}, fmt.Errorf("upstream file of %s: %w", entry.name, err)
			}
		}
	case s.mechanism == byModule:
		for i, entry := range sites {
			if served && entry.upstream == s.sites[i].upstream {
				continue
			}
			if err := s.point(entry); err != nil {
				return time.Time{}, fmt.Errorf("pointer file of %s: %w", entry.name, err)
			}
			// The module reads the file of a site that it does not serve
			// yet when the configuration with the site is loaded.
			if served {
				if err := s.load(ctx, entry); err != nil {
					return time.Time{}, fmt.Errorf("load of the pointer file of %s: %w", entry.name, err)
				}
			}
		}
	case s.mechanism == byAdmin && served:
		for i, entry := range sites {
			if entry.upstream == s.sites[i].upstream {
				continue
			}
			if err := s.redial(ctx, entry); err != nil {
				return time.Time{}, fmt.Errorf("dial address of %s: %w", entry.name, err)
			}
		}
	default:
		served = false
	}
	reported := time.Now()
	if !served {
		var err error
		if reported, err = s.activate(ctx, sites, s.mechanism.options()...); err != nil {
			return time.Time{}, err
		}
	}
	s.sites = slices.Clone(sites)
	return reported, nil
}

// point makes the upstream of a site the content of its file: the alias and
// a line feed, written beside the file and renamed over it, so that Caddy
// reads the old content or the new one. The harness does not flush the
// file, because it measures no restart.
func (s *server) point(entry site) error {
	alias, _, err := net.SplitHostPort(entry.upstream)
	if err != nil {
		return err
	}
	name := filepath.Join(pointerDir, entry.name)
	if s.mechanism == byModule {
		name = filepath.Join(pointerDir, moduleApp, entry.name)
	}
	if err := s.config.WriteFile(name+".new", []byte(alias+"\n"), 0o600); err != nil {
		return err
	}
	return s.config.Rename(name+".new", name)
}

// adminRoute, adminMatch and adminHandler are the parts of the
// configuration of Caddy that lead to the upstreams of a site.
type adminRoute struct {
	Match  []adminMatch   `json:"match"`
	Handle []adminHandler `json:"handle"`
}

type adminMatch struct {
	Host []string `json:"host"`
}

type adminHandler struct {
	Routes    []adminRoute `json:"routes"`
	Upstreams []struct {
		Dial string `json:"dial"`
	} `json:"upstreams"`
}

// dialPaths returns the configuration path of every dial address below the
// route with the given configuration path.
func dialPaths(at string, route adminRoute) []string {
	var paths []string
	for i, handler := range route.Handle {
		handle := fmt.Sprintf("%s/handle/%d", at, i)
		for j := range handler.Upstreams {
			paths = append(paths, fmt.Sprintf("%s/upstreams/%d/dial", handle, j))
		}
		for j, nested := range handler.Routes {
			paths = append(paths, dialPaths(fmt.Sprintf("%s/routes/%d", handle, j), nested)...)
		}
	}
	return paths
}

// dialPath finds the configuration path of the dial address of the one
// upstream of the site with the given host name.
func (s *server) dialPath(ctx context.Context, host string) (string, error) {
	out, err := docker(ctx, commandTimeout, "exec", "--", s.ingress,
		"wget", "-q", "-O", "-", "-T", "5", "http://"+adminAddress+"/config/apps/http/servers")
	if err != nil {
		return "", err
	}
	var servers map[string]struct {
		Routes []adminRoute `json:"routes"`
	}
	if err := json.Unmarshal([]byte(out), &servers); err != nil {
		return "", fmt.Errorf("servers of the configuration: %w", err)
	}
	var found []string
	for name, srv := range servers {
		for i, route := range srv.Routes {
			if slices.ContainsFunc(route.Match, func(m adminMatch) bool { return slices.Contains(m.Host, host) }) {
				found = append(found, dialPaths(fmt.Sprintf("/config/apps/http/servers/%s/routes/%d", name, i), route)...)
			}
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("dial addresses of the site %s: got %d, want 1", host, len(found))
	}
	return found[0], nil
}

// redial sets the dial address of the upstream of a site through the admin
// endpoint. The request returns when Caddy has applied the change.
func (s *server) redial(ctx context.Context, entry site) error {
	path, found := s.dials[entry.host]
	if !found {
		var err error
		if path, err = s.dialPath(ctx, entry.host); err != nil {
			return err
		}
		s.dials[entry.host] = path
	}
	value, err := json.Marshal(entry.upstream)
	if err != nil {
		return err
	}
	_, err = docker(ctx, reloadTimeout, "exec", "--", s.ingress,
		"wget", "-q", "-O", "/dev/null", "-T", "60", "--header", "Content-Type: application/json",
		"--post-data", string(value), "http://"+adminAddress+path)
	return err
}

// frontText returns the configuration of the second instance: it serves
// both host names with the certificate of the harness and forwards every
// request to the ingress, which it tries again for the time relayTry.
func (s *server) frontText() string {
	var retry string
	if s.mechanism == byRelayAll {
		retry = fmt.Sprintf("\t\tlb_retry_match {\n\t\t\tmethod GET POST\n\t\t}\n\t\trequest_buffers %s\n", relayBuffer)
	}
	return fmt.Sprintf("# starshift switchtest; second instance\n{\n\tpersist_config off\n}\n"+
		"%s, %s {\n\ttls %s/tls/cert.pem %s/tls/key.pem\n\treverse_proxy %s:%d {\n\t\tlb_try_duration %s\n%s\t}\n}\n",
		hostA, hostB, configDir, configDir, s.name, relayPort, relayTry, retry)
}

// startFront starts the second instance in a container of its own and
// waits until its admin endpoint answers. The container is removed when the
// test ends.
func (s *server) startFront(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := s.config.WriteFile(frontFile, []byte(s.frontText()), 0o600); err != nil {
		t.Fatalf("configuration of the second instance: %v", err)
	}
	name := s.name + "-front"
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		if t.Failed() {
			t.Logf("log of the second instance:\n%s", logTail(ctx, name))
		}
		if _, err := docker(ctx, commandTimeout, "rm", "--force", "--volumes", "--", name); err != nil {
			t.Errorf("remove the second instance: %v", err)
		}
	})
	id, err := s.create(ctx, commandTimeout, "run", "--detach",
		"--name", name,
		"--label", componentLabel,
		"--network", s.name,
		"--cpuset-cpus", serverCPUs,
		"--restart", "no",
		"--mount", "type=bind,source="+s.dir+",target="+configDir+",readonly",
		"--", caddyImage,
		"caddy", "run", "--config", configDir+"/"+frontFile, "--adapter", "caddyfile")
	if err != nil {
		t.Fatalf("start the second instance: %v", err)
	}
	s.front = strings.TrimSpace(id)
	for deadline := time.Now().Add(startTimeout); ; {
		_, err := docker(ctx, commandTimeout, "exec", "--", s.front,
			"wget", "-q", "-O", "/dev/null", "-T", "5", "http://"+adminAddress+"/config/")
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second instance did not start within %s: %v", startTimeout, err)
		}
		if !sleep(ctx, 200*time.Millisecond) {
			t.Fatalf("interrupted while the second instance started: %v", context.Cause(ctx))
		}
	}
}
