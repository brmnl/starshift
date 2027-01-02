// Package caddymodel is a model of the program of the ingress image for
// the tests that run against the model server of internal/engine/model:
// Caddy with the switch module, as far as starshift talks to it. It
// answers the commands that starshift runs in the ingress container and
// in a helper container of the image, and it keeps what the real program
// keeps: the loaded generation, and the table of the switch module with
// its targets and their leases.
//
// The model reads the files of the ingress configuration from the state
// directory of the model server, as the real program reads them through
// its mount. It reads a pointer file when the program starts, when it
// loads a configuration, and on the request "load", and never otherwise
// (docs/design/ingress.md, section 3.1).
//
// It is test support only: no product code imports it.
package caddymodel

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
)

// configDir is the directory of the ingress configuration in the
// container, which is the directory "ingress" of the state directory.
const configDir = "/etc/caddy"

// target is one target of a service in the table of the module.
type target struct {
	id    string
	alias string
	// leases is the number of requests counted against the target, and
	// until the time at which they have ended. The zero time means that
	// they do not end by themselves.
	leases int
	until  time.Time
}

// service is one service in the table of the module.
type service struct {
	current *target
	former  []*target
	fault   string
}

// Caddy is the program of one ingress image on one model server. The
// fields that are exported script it, and a test sets them before the
// program runs; the methods are safe for use while it runs.
type Caddy struct {
	// Version is the version of Caddy, without a leading "v".
	Version string
	// Module states that the program holds the switch module, and Line
	// the line of that module.
	Module bool
	Line   int
	// Further holds the lines that the program lists for the modules that
	// are not part of the Caddy distribution, besides the switch module.
	Further []string
	// Reject returns the message with which the program rejects a
	// configuration, or an empty text for one that it accepts. The text
	// is the main file with every site file that it imports. Nil accepts
	// every configuration that names the line of the module.
	Reject func(text string) string
	// Probe answers a probe that the subcommand starshift-probe sends to
	// another container: it returns the status of the response, or zero
	// where no connection can be opened. A connection check asks it with
	// the path "/" and opens a connection where it returns a status. Nil
	// answers 200.
	Probe func(alias string, port int, path string) int
	// Certificate answers a certificate check of the subcommand
	// starshift-probe for a host name: whether the ingress holds a valid
	// certificate for it that the roots of the container, and the file of
	// root where it is not empty, trust. root is the argument of --root.
	// Nil answers true.
	Certificate func(host, root string) bool
	// Stuck makes the module answer a request "load" with an error and
	// change nothing, for a pointer file that holds the given upstream
	// alias: the switch is then not confirmed. Nil lets every load pass.
	Stuck func(alias string) bool

	mu    sync.Mutex
	root  string
	now   func() time.Time
	start int
	// loaded is the number of the generation that runs, and reloads the
	// number of configurations that were loaded since the first start.
	loaded   uint64
	reloads  int
	switches int
	table    map[string]*service
	// named holds the services that the loaded configuration names.
	named map[string]bool
	// requests counts the requests "load" that were answered.
	loads int
}

// New returns the program for a model server whose state directory has
// the given root. now is the clock of the model server.
func New(root string, now func() time.Time) *Caddy {
	return &Caddy{Version: "2.11.9", Module: true, Line: 1, root: root, now: now, table: map[string]*service{}, named: map[string]bool{}}
}

// Image returns the image of the program for the model server.
func (c *Caddy) Image() model.Image {
	process := model.Process{Begin: c.begin, Exec: c.exec}
	return model.Image{
		Process:  process,
		Commands: map[string]model.Process{"caddy": process},
		Paths:    map[string]engine.PathStat{configDir: {Name: "caddy", Mode: fs.ModeDir | 0o755}},
	}
}

// Loaded returns the number of the generation that the program runs, and
// Reloads the number of configurations that it loaded after its first.
func (c *Caddy) Loaded() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loaded
}

// Reloads returns the number of reloads that the program carried out.
func (c *Caddy) Reloads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reloads
}

// Loads returns the number of requests "load" that the module answered
// with success.
func (c *Caddy) Loads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loads
}

// Current returns the upstream alias that the module forwards the
// requests of a service to, or an empty text where it has no target.
func (c *Caddy) Current(app, name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.table[app+"/"+name]; s != nil && s.current != nil {
		return s.current.alias
	}
	return ""
}

// Hold counts requests against the target of an upstream alias of a
// service, as requests in progress do. With a duration they end after
// it; with zero they stay until Release.
func (c *Caddy) Hold(app, name, alias string, leases int, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.table[app+"/"+name]
	if s == nil {
		return
	}
	for _, t := range append([]*target{s.current}, s.former...) {
		if t != nil && t.alias == alias {
			t.leases = leases
			t.until = time.Time{}
			if d > 0 {
				t.until = c.now().Add(d)
			}
		}
	}
}

// Release ends every request that is counted against a service.
func (c *Caddy) Release(app, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.table[app+"/"+name]; s != nil {
		for _, t := range append([]*target{s.current}, s.former...) {
			if t != nil {
				t.leases = 0
			}
		}
	}
}

// left returns the number of leases of a target at the present time.
func (c *Caddy) left(t *target) int {
	if t.leases > 0 && !t.until.IsZero() && !c.now().Before(t.until) {
		t.leases = 0
	}
	return t.leases
}

// file returns the path of a file of the container on the disk of the
// test, and whether the path lies in the directory of the configuration.
func (c *Caddy) file(path string) (string, bool) {
	rest, found := strings.CutPrefix(path, configDir+"/")
	if !found || !filepath.IsLocal(rest) {
		return "", false
	}
	return filepath.Join(c.root, "ingress", rest), true
}

var (
	importLine  = regexp.MustCompile(`(?m)^import (\S+)/\*\.caddy$`)
	serviceLine = regexp.MustCompile(`(?m)^\s+starshift ([a-z0-9-]+) ([a-z0-9-]+)$`)
	lineOption  = regexp.MustCompile(`(?m)^\tstarshift \{\n\t\tline (\d+)\n\t\}$`)
	generation  = regexp.MustCompile(`^# starshift generation (\d+);`)
)

// configuration reads a main file with the site files that it imports.
func (c *Caddy) configuration(path string) (string, error) {
	file, ok := c.file(path)
	if !ok {
		return "", fmt.Errorf("reading config from file: open %s: no such file or directory", path)
	}
	main, err := os.ReadFile(file) //nolint:gosec // The file is one of the state directory of the test.
	if err != nil {
		return "", fmt.Errorf("reading config from file: open %s: no such file or directory", path)
	}
	text := string(main)
	for _, match := range importLine.FindAllStringSubmatch(text, -1) {
		dir, ok := c.file(match[1] + "/x")
		if !ok {
			continue
		}
		sites, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*.caddy"))
		slices.Sort(sites)
		for _, site := range sites {
			content, err := os.ReadFile(site) //nolint:gosec // The file is one of the state directory of the test.
			if err != nil {
				return "", fmt.Errorf("reading config from file: %w", err)
			}
			text += string(content)
		}
	}
	return text, nil
}

// refusal returns the message with which the program rejects a
// configuration, or an empty text.
func (c *Caddy) refusal(text string) string {
	option := lineOption.FindStringSubmatch(text)
	switch {
	case !c.Module && strings.Contains(text, "starshift"):
		return "adapting config using caddyfile: /etc/caddy/Caddyfile:10: unrecognized global option: starshift"
	case c.Module && option == nil:
		return "adapting config using caddyfile: the global option starshift, which names the line of the switch module, is missing"
	case c.Module && option[1] != strconv.Itoa(c.Line):
		return fmt.Sprintf("loading config: starshift: the configuration names line %s of the switch module, and this module is of line %d", option[1], c.Line)
	case c.Reject != nil:
		return c.Reject(text)
	}
	return ""
}

// load makes a configuration the running one and reads the pointer file
// of every service that it names. The table and the leases outlast it.
func (c *Caddy) load(text string) {
	if match := generation.FindStringSubmatch(text); match != nil {
		c.loaded, _ = strconv.ParseUint(match[1], 10, 64)
	}
	c.named = map[string]bool{}
	for _, match := range serviceLine.FindAllStringSubmatch(text, -1) {
		key := match[1] + "/" + match[2]
		c.named[key] = true
		c.read(key)
	}
	c.leave()
}

// leave takes every service out of the table that no configuration names
// and on whose targets no request holds a lease: a service stays in the
// table while either holds, and leaves it with its last request.
func (c *Caddy) leave() {
	for key, s := range c.table {
		if c.named[key] {
			continue
		}
		held := false
		for _, t := range append([]*target{s.current}, s.former...) {
			held = held || (t != nil && c.left(t) > 0)
		}
		if !held {
			delete(c.table, key)
		}
	}
}

// read reads the pointer file of a service and makes its content the
// current target. It returns the target that was replaced, and false
// when the file is missing or damaged, which changes nothing.
func (c *Caddy) read(key string) (replaced *target, ok bool) {
	s := c.table[key]
	if s == nil {
		s = &service{}
		c.table[key] = s
	}
	content, err := os.ReadFile(filepath.Join(c.root, "ingress", "upstreams", filepath.FromSlash(key)))
	alias, terminated := strings.CutSuffix(string(content), "\n")
	if err != nil || !terminated || alias == "" || strings.ContainsAny(alias, " \n/") {
		s.fault = "pointer_missing"
		if err == nil {
			s.fault = "pointer_malformed"
		}
		return nil, false
	}
	s.fault = ""
	if s.current != nil && s.current.alias == alias {
		return nil, true
	}
	c.switches++
	replaced = s.current
	if replaced != nil {
		s.former = append(s.former, replaced)
	}
	s.current = &target{id: fmt.Sprintf("%016x-%d", c.start, c.switches), alias: alias}
	return replaced, true
}

// begin is the process of a container of the image.
func (c *Caddy) begin(command []string, uploads []model.Upload) model.Begun {
	c.mu.Lock()
	defer c.mu.Unlock()
	done := func(code int, lines ...string) model.Begun {
		return model.Begun{Output: lines, Exit: &model.Exit{After: 100 * time.Millisecond, Code: code}}
	}
	if len(command) < 2 || command[0] != "caddy" {
		return done(127, "exec: command not found")
	}
	switch command[1] {
	case "version":
		return done(0, "v"+c.Version+" h1:model")
	case "list-modules":
		lines := []string{"admin.api.load v" + c.Version, "http.handlers.reverse_proxy v" + c.Version, "tls.issuance.internal v" + c.Version, "", "  Standard modules: 3", ""}
		if c.Module {
			lines = append(lines, "admin.api.starshift", "http.handlers.starshift", "", "  Non-standard modules: 2", "")
		}
		return done(0, lines...)
	case "validate":
		text := ""
		for _, upload := range uploads {
			reader := tar.NewReader(bytes.NewReader(upload.Archive))
			for {
				header, err := reader.Next()
				if err != nil {
					break
				}
				if header.Name == "Caddyfile" {
					content, _ := io.ReadAll(reader)
					text = string(content)
				}
			}
		}
		if message := c.refusal(text); message != "" {
			return done(1, "Error: "+message)
		}
		return done(0, "Valid configuration")
	case "run":
		// The program starts from the stored configuration. Its table is
		// empty: the connections of an earlier process ended with it.
		c.start++
		c.table, c.named, c.loaded = map[string]*service{}, map[string]bool{}, 0
		text, err := c.configuration(argument(command, "--config"))
		if err != nil {
			return done(1, "Error: "+err.Error())
		}
		if message := c.refusal(text); message != "" {
			return done(1, "Error: "+message)
		}
		c.load(text)
		return model.Begun{Output: []string{`{"level":"info","msg":"serving initial configuration"}`}}
	}
	return done(1, "Error: unknown command")
}

// argument returns the value that follows a flag of a command.
func argument(command []string, flag string) string {
	for i := 0; i+1 < len(command); i++ {
		if command[i] == flag {
			return command[i+1]
		}
	}
	return ""
}

// exec answers a process that an exec starts in the ingress container.
func (c *Caddy) exec(command []string, _ []byte) model.ExecResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	fail := func(message string) model.ExecResult {
		return model.ExecResult{Code: 1, Stderr: []byte(`{"level":"error","msg":"` + message + `"}` + "\nError: " + message + "\n"), After: 50 * time.Millisecond}
	}
	switch {
	case len(command) >= 2 && command[0] == "caddy" && (command[1] == "adapt" || command[1] == "reload"):
		text, err := c.configuration(argument(command, "--config"))
		if err != nil {
			return fail(err.Error())
		}
		message := c.refusal(text)
		switch {
		case message != "" && command[1] == "adapt":
			return fail(message)
		case message != "":
			return fail(`sending configuration to instance: caddy responded with error: HTTP 400: {"error":"loading config: loading new config: ` + message + `"}`)
		case command[1] == "adapt":
			return model.ExecResult{Stdout: []byte("{}\n"), After: 50 * time.Millisecond}
		}
		before := c.loaded
		c.load(text)
		if c.loaded != before {
			c.reloads++
		}
		return model.ExecResult{After: 100 * time.Millisecond}
	case len(command) >= 2 && command[0] == "caddy" && command[1] == "version":
		return model.ExecResult{Stdout: []byte("v" + c.Version + " h1:model\n"), After: 50 * time.Millisecond}
	case len(command) == 4 && command[0] == "caddy" && command[1] == "list-modules" && command[2] == "--versions" && command[3] == "--skip-standard":
		listed := c.Further
		if c.Module {
			listed = append([]string{"admin.api.starshift v1.0.0", "http.handlers.starshift v1.0.0"}, listed...)
		}
		return model.ExecResult{Stdout: []byte(strings.Join(listed, "\n") + "\n\n  Non-standard modules: " + strconv.Itoa(len(listed)) + "\n"), After: 50 * time.Millisecond}
	case len(command) >= 2 && command[0] == "caddy" && command[1] == "starshift-probe":
		return c.probe(command)
	case len(command) >= 2 && command[0] == "wget":
		return c.wget(command)
	}
	return model.ExecResult{Code: 127, Stderr: []byte("exec: " + strings.Join(command, " ") + ": not found\n")}
}

// probe answers the subcommand starshift-probe of the switch module: a
// probe or a connection check of another container, whose result is one
// line of JSON.
func (c *Caddy) probe(command []string) model.ExecResult {
	if !c.Module {
		return model.ExecResult{Code: 1, Stderr: []byte("Error: unknown command \"starshift-probe\" for \"caddy\"\n"), After: 20 * time.Millisecond}
	}
	address := argument(command, "--address")
	colon := strings.LastIndexByte(address, ':')
	if colon < 0 {
		colon = len(address)
	}
	host, portText := address[:colon], strings.TrimPrefix(address[colon:], ":")
	port, _ := strconv.Atoi(portText)
	if host == "" || port == 0 || argument(command, "--timeout") == "" {
		return model.ExecResult{Code: 2, Stderr: []byte("starshift-probe: --address is no host and port\n"), After: 20 * time.Millisecond}
	}
	if root := argument(command, "--root"); root != "" && argument(command, "--certificate") == "" {
		return model.ExecResult{Code: 2, Stderr: []byte("starshift-probe: --root is given without --certificate\n"), After: 20 * time.Millisecond}
	}
	if host := argument(command, "--certificate"); host != "" {
		held := c.Certificate == nil || c.Certificate(host, argument(command, "--root"))
		if held {
			return model.ExecResult{Stdout: []byte(fmt.Sprintf(`{"line":%d,"certificate":true,"not_after":"2027-03-31T12:00:00Z"}`+"\n", c.Line)), After: 20 * time.Millisecond}
		}
		return model.ExecResult{Stdout: []byte(fmt.Sprintf(`{"line":%d,"certificate":false,"error":"remote error: tls: internal error"}`+"\n", c.Line)), After: 20 * time.Millisecond}
	}
	path := argument(command, "--path")
	if slices.Contains(command, "--connect") {
		path = "/"
	}
	status := 200
	if c.Probe != nil {
		status = c.Probe(host, port, path)
	}
	refused := "dial tcp " + address + ": connect: connection refused"
	var line string
	switch {
	case slices.Contains(command, "--connect") && status == 0:
		line = fmt.Sprintf(`{"line":%d,"connected":false,"error":%q}`, c.Line, refused)
	case slices.Contains(command, "--connect"):
		line = fmt.Sprintf(`{"line":%d,"connected":true}`, c.Line)
	case status == 0:
		line = fmt.Sprintf(`{"line":%d,"status":0,"error":%q}`, c.Line, "Get \"http://"+address+path+"\": "+refused)
	default:
		line = fmt.Sprintf(`{"line":%d,"status":%d}`, c.Line, status)
	}
	return model.ExecResult{Stdout: []byte(line + "\n"), After: 20 * time.Millisecond}
}

// statusText names a status as a response line does.
func statusText(status int) string {
	names := map[int]string{200: "OK", 204: "No Content", 301: "Moved Permanently", 404: "Not Found", 405: "Method Not Allowed", 422: "Unprocessable Entity", 500: "Internal Server Error", 502: "Bad Gateway", 503: "Service Unavailable"}
	if name, known := names[status]; known {
		return "HTTP/1.1 " + strconv.Itoa(status) + " " + name
	}
	return "HTTP/1.1 " + strconv.Itoa(status) + " Status"
}

// wget answers a request that wget sends from the ingress container.
func (c *Caddy) wget(command []string) model.ExecResult {
	address, err := url.Parse(command[len(command)-1])
	if err != nil {
		return model.ExecResult{Code: 1, Stderr: []byte("wget: bad address\n")}
	}
	shown := slices.Contains(command, "-S")
	answer := func(status int, body []byte, after time.Duration) model.ExecResult {
		var stderr []byte
		if shown {
			stderr = []byte("  " + statusText(status) + "\n  Connection: close\n  \n")
		}
		if status >= 400 {
			stderr = append(stderr, []byte("wget: server returned error: "+statusText(status)+"\n")...)
			return model.ExecResult{Code: 1, Stderr: stderr, After: 20*time.Millisecond + after}
		}
		return model.ExecResult{Stdout: body, Stderr: stderr, After: 20*time.Millisecond + after}
	}
	if address.Host != "127.0.0.1:2019" {
		// The switch module sends the probes; wget reaches the address of
		// another container in no request of starshift.
		return model.ExecResult{Code: 1, Stderr: []byte("wget: can't connect to remote host (" + address.Hostname() + "): Connection refused\n"), After: 20 * time.Millisecond}
	}
	request, found := strings.CutPrefix(address.Path, "/starshift/")
	if !c.Module || !found {
		return answer(404, nil, 0)
	}
	query := address.Query()
	key := query.Get("app") + "/" + query.Get("service")
	module := map[string]any{"line": c.Line, "version": strconv.Itoa(c.Line) + ".0.0"}
	view := func(t *target) map[string]any {
		return map[string]any{"id": t.id, "upstream": t.alias, "leases": c.left(t)}
	}
	draining := func(s *service) []map[string]any {
		list := []map[string]any{}
		kept := s.former[:0]
		for _, t := range s.former {
			if c.left(t) > 0 {
				list = append(list, view(t))
				kept = append(kept, t)
			}
		}
		s.former = kept
		return list
	}
	encode := func(value map[string]any) []byte {
		value["module"] = module
		body, _ := json.Marshal(value)
		return append(body, '\n')
	}
	c.leave()
	switch request {
	case "load":
		if !slices.Contains(command, "--post-data") {
			return answer(405, nil, 0)
		}
		if !c.named[key] {
			return answer(404, nil, 0)
		}
		if c.Stuck != nil {
			content, _ := os.ReadFile(filepath.Join(c.root, "ingress", "upstreams", filepath.FromSlash(key)))
			if c.Stuck(strings.TrimSuffix(string(content), "\n")) {
				return answer(500, nil, 0)
			}
		}
		s := c.table[key]
		former := slices.Clone(s.former)
		replaced, ok := c.read(key)
		if !ok {
			return answer(422, nil, 0)
		}
		c.loads++
		body := map[string]any{"app": query.Get("app"), "service": query.Get("service"), "current": view(s.current), "replaced": nil}
		if replaced != nil {
			body["replaced"] = view(replaced)
		}
		// Every former target that still has a lease is listed, the
		// replaced one among them.
		s.former = former
		if replaced != nil {
			s.former = append(s.former, replaced)
		}
		body["draining"] = draining(s)
		return answer(200, encode(body), 50*time.Millisecond)
	case "idle":
		id := query.Get("target")
		wait, _ := time.ParseDuration(query.Get("wait"))
		body := map[string]any{"app": query.Get("app"), "service": query.Get("service"), "target": id, "known": false, "current": false, "idle": true, "leases": 0}
		var after time.Duration
		if s := c.table[key]; s != nil {
			for _, t := range append([]*target{s.current}, s.former...) {
				if t == nil || t.id != id {
					continue
				}
				leases := c.left(t)
				if leases > 0 && wait > 0 && t != s.current {
					// The answer for the current target is not delayed.
					// That for a former one comes when the last request has ended or
					// when the wait is over.
					after = wait
					if !t.until.IsZero() && t.until.Sub(c.now()) <= wait {
						after = t.until.Sub(c.now())
						leases, t.leases = 0, 0
					}
				}
				body["known"], body["current"] = true, t == s.current
				body["idle"], body["leases"] = t != s.current && leases == 0, leases
			}
		}
		return answer(200, encode(body), after)
	case "state":
		keys := make([]string, 0, len(c.table))
		for key := range c.table {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		services := []map[string]any{}
		for _, key := range keys {
			s := c.table[key]
			app, name, _ := strings.Cut(key, "/")
			entry := map[string]any{"app": app, "service": name, "file": key, "current": nil, "draining": draining(s), "fault": nil}
			if s.current != nil {
				entry["current"] = view(s.current)
			}
			if s.fault != "" {
				entry["fault"] = map[string]any{"code": s.fault, "message": "the pointer file could not be read"}
			}
			services = append(services, entry)
		}
		return answer(200, encode(map[string]any{"instance": fmt.Sprintf("%016x", c.start), "directory": configDir + "/upstreams", "services": services}), 0)
	}
	return answer(404, nil, 0)
}
