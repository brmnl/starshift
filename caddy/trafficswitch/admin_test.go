package trafficswitch

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/caddy/internal/pointer"
)

// update writes the golden files of the answers again.
var update = flag.Bool("update", false, "write the golden files of testdata again") //nolint:gochecknoglobals // A flag of the test program.

// golden compares an answer of the module with the file of testdata. The
// value of the instance and the directory of the test are replaced by fixed
// texts, and the JSON is indented.
func golden(t *testing.T, p *proxy, name string, content []byte) {
	t.Helper()
	text := strings.ReplaceAll(string(content), p.directory, "/etc/caddy/upstreams")
	text = regexp.MustCompile(`[0-9a-f]{16}(-[0-9]+)?`).ReplaceAllString(text, "0123456789abcdef$1")
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(text), "", "  "); err != nil {
		t.Fatalf("answer %s: %v in %s", name, err, content)
	}
	file := filepath.Join("testdata", name+".json")
	if *update {
		if err := os.WriteFile(file, indented.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file) //nolint:gosec // A file of testdata, by a name that the test states.
	if err != nil {
		t.Fatal(err)
	}
	if got := indented.String(); got != string(want) {
		t.Errorf("answer %s:\ngot:\n%s\nwant:\n%s\nrun the test with -update when the change is intended", name, got, want)
	}
}

// The answers of the three requests have the members that the comment of
// the package states.
//
// Spec: ING-049
func TestAdmin_Answers(t *testing.T) {
	backends, port := startBackends(t, oldAlias, newAlias)
	p := newProxy(t, port)
	// The service of the blog starts without a pointer file.
	p.writePointer(shop, web, oldAlias+"\n")
	p.run(layout{routes: []served{{prefix: "/blog", app: blog, service: web}, {app: shop, service: web}}})
	rest := p.stream(t.Context())

	check := func(name, method, path string, status int) {
		t.Helper()
		got, header, content := p.call(method, path, nil)
		if got != status {
			t.Errorf("%s: got status %d and %s, want %d", name, got, content, status)
		}
		if header.Get("Content-Type") != "application/json" || header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: got the header %v, want JSON that is neither read as anything else nor stored", name, header)
		}
		golden(t, p, name, content)
	}
	old := p.current().ID
	p.writePointer(shop, web, newAlias+"\n")
	check("load", http.MethodPost, pathLoad+query(shop, web), http.StatusOK)
	check("load_unchanged", http.MethodPost, pathLoad+query(shop, web), http.StatusOK)
	check("load_fault", http.MethodPost, pathLoad+query(blog, web), http.StatusUnprocessableEntity)
	check("idle", http.MethodGet, pathIdle+query(shop, web, parameterTarget, old), http.StatusOK)
	check("idle_current", http.MethodGet, pathIdle+query(shop, web, parameterTarget, p.current().ID, parameterWait, "5s"), http.StatusOK)
	check("state", http.MethodGet, pathState, http.StatusOK)

	backends[oldAlias].end()
	if _, err := rest(); err != nil {
		t.Errorf("rest of the stream: %v", err)
	}
	p.freed(old)
	check("idle_unknown", http.MethodGet, pathIdle+query(shop, web, parameterTarget, old), http.StatusOK)

	p.stop()
	// Without a service the table is empty.
	p.run(layout{})
	check("state_empty", http.MethodGet, pathState, http.StatusOK)
}

// A request that the module refuses is answered with its status and a
// stable code, and nothing of the request appears in the answer.
//
// Spec: ING-049
func TestAdmin_Refusals(t *testing.T) {
	_, port := startBackends(t, oldAlias)
	p := start(t, port)
	current := p.current()
	instance := p.state().Instance
	const hostile = `<script>alert("x")</script>`
	service := query(shop, web)

	tests := []struct {
		name   string
		method string
		path   string
		body   string
		status int
		code   string
	}{
		{name: "load_with_get", method: http.MethodGet, path: pathLoad + service, status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "load_with_put", method: http.MethodPut, path: pathLoad + service, status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "load_with_delete", method: http.MethodDelete, path: pathLoad + service, status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "idle_with_post", method: http.MethodPost, path: pathIdle + query(shop, web, parameterTarget, current.ID), status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "state_with_post", method: http.MethodPost, path: pathState, status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "state_with_delete", method: http.MethodDelete, path: pathState, status: http.StatusMethodNotAllowed, code: codeMethod},
		{name: "load_without_names", method: http.MethodPost, path: pathLoad, status: http.StatusBadRequest, code: codeApp},
		{name: "load_without_service", method: http.MethodPost, path: pathLoad + "?app=" + shop, status: http.StatusBadRequest, code: codeService},
		{name: "load_with_hostile_application", method: http.MethodPost, path: pathLoad + query(hostile, web), status: http.StatusBadRequest, code: codeApp},
		{name: "load_with_hostile_service", method: http.MethodPost, path: pathLoad + query(shop, hostile), status: http.StatusBadRequest, code: codeService},
		{name: "load_with_long_application", method: http.MethodPost, path: pathLoad + query(strings.Repeat("a", 129), web), status: http.StatusBadRequest, code: codeApp},
		{name: "load_with_unknown_parameter", method: http.MethodPost, path: pathLoad + service + "&" + url.QueryEscape(hostile) + "=1", status: http.StatusBadRequest, code: codeParameter},
		{name: "load_with_file_parameter", method: http.MethodPost, path: pathLoad + service + "&file=/etc/passwd", status: http.StatusBadRequest, code: codeParameter},
		{name: "load_with_repeated_parameter", method: http.MethodPost, path: pathLoad + service + "&app=" + blog, status: http.StatusBadRequest, code: codeRepeated},
		{name: "load_with_unreadable_query", method: http.MethodPost, path: pathLoad + "?app=%zz", status: http.StatusBadRequest, code: codeParameter},
		{name: "load_of_unknown_service", method: http.MethodPost, path: pathLoad + query(shop, "api"), status: http.StatusNotFound, code: codeUnknownService},
		{name: "load_of_unknown_application", method: http.MethodPost, path: pathLoad + query(blog, web), status: http.StatusNotFound, code: codeUnknownService},
		{name: "load_with_large_body", method: http.MethodPost, path: pathLoad + service, body: strings.Repeat("x", maxBody+1), status: http.StatusRequestEntityTooLarge, code: codeBodySize},
		{name: "idle_without_target", method: http.MethodGet, path: pathIdle + service, status: http.StatusBadRequest, code: codeTarget},
		{name: "idle_with_alias", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, oldAlias), status: http.StatusBadRequest, code: codeTarget},
		{name: "idle_with_hostile_target", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, hostile), status: http.StatusBadRequest, code: codeTarget},
		{name: "idle_with_target_not_given_out", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, instance+"-999"), status: http.StatusBadRequest, code: codeTarget},
		{name: "idle_with_long_wait", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, "5.001s"), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_wait_of_minutes", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, "10m"), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_negative_wait", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, "-1s"), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_wait_without_unit", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, "5"), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_hostile_wait", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, hostile), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_empty_wait", method: http.MethodGet, path: pathIdle + query(shop, web, parameterTarget, current.ID, parameterWait, ""), status: http.StatusBadRequest, code: codeWait},
		{name: "idle_with_hostile_application", method: http.MethodGet, path: pathIdle + query(hostile, web, parameterTarget, current.ID), status: http.StatusBadRequest, code: codeApp},
		{name: "state_with_parameter", method: http.MethodGet, path: pathState + service, status: http.StatusBadRequest, code: codeParameter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body io.Reader
			if tt.body != "" {
				body = strings.NewReader(tt.body)
			}
			status, header, content := p.call(tt.method, tt.path, body)
			var answer errorAnswer
			decode(t, content, &answer)
			if status != tt.status || answer.Error.Code != tt.code || answer.Error.Message == "" || answer.Module != thisModule() {
				t.Errorf("got status %d and %+v, want status %d, the code %s and a message", status, answer, tt.status, tt.code)
			}
			if got := header.Get("Content-Type"); got != "application/json" {
				t.Errorf("content type: got %q, want JSON", got)
			}
			if tt.status == http.StatusMethodNotAllowed && header.Get("Allow") == "" {
				t.Errorf("header Allow of a refused method: got none, want the accepted method")
			}
			for _, part := range []string{"<", ">", "script", "passwd", "%zz"} {
				if strings.Contains(string(content), part) {
					t.Errorf("answer %s: holds %q of the request, want nothing of it", content, part)
				}
			}
		})
	}

	// Nothing has changed.
	if got := p.current(); got != current {
		t.Errorf("current target after the refused requests: got %+v, want %+v", got, current)
	}
	// A small body of a request "load" is accepted and dropped, and a wait
	// of the longest time is accepted.
	status, _, content := p.call(http.MethodPost, pathLoad+service, strings.NewReader(strings.Repeat("x", maxBody)))
	if status != http.StatusOK {
		t.Errorf("load with a body of %d bytes: got status %d and %s, want 200", maxBody, status, content)
	}
	if got := p.idleOf(shop, current.ID, MaxWait); !got.Current {
		t.Errorf("idle with the longest wait: got %+v, want the current target", got)
	}
	// The codes of a pointer file are those that the tests of the files
	// check.
	if err := os.Remove(filepath.Join(p.directory, shop, web)); err != nil {
		t.Fatal(err)
	}
	p.loadFails(http.StatusUnprocessableEntity, pointer.CodeMissing)
}

// The line of the module is the first number of its version.
func TestVersion(t *testing.T) {
	major, _, found := strings.Cut(Version, ".")
	if !found || major != strconv.Itoa(Line) {
		t.Errorf("version %q and line %d: want the line as the first number of the version", Version, Line)
	}
	if !regexp.MustCompile(`^[1-9][0-9]*\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(Version) {
		t.Errorf("version %q: want three numbers", Version)
	}
}
