package trafficswitch

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
)

// The access log that the generated site file of starshift writes: one
// JSON object for each request to a configured host name, without request
// and response headers unless the route names them, with the project, the
// environment and the service of the route, with the address fields
// masked and the query removed where the route asks for it, and no entry
// for a request to a host name that no site names
// (docs/spec/07-tls-and-request-handling.md, TLS-028 and TLS-029;
// F-1152).
//
// Spec: TLS-028, TLS-029
func TestAccessLog(t *testing.T) {
	port, admin := freePort(t), freePort(t)
	// The service of shop.test names itself in a response header.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Served-By", "web-1")
		_, _ = w.Write([]byte("shop"))
	}))
	t.Cleanup(upstream.Close)
	backend := strings.TrimPrefix(upstream.URL, "http://")
	dir := t.TempDir()
	logFile := filepath.Join(dir, "access.log")
	// The site blocks are those that internal/ingress generates, with a
	// file in the place of the standard error stream.
	output := "\t\toutput file " + logFile + "\n"
	text := fmt.Sprintf("{\n\tadmin 127.0.0.1:%d\n\tstorage file_system %s\n\tpersist_config off\n\tauto_https disable_redirects\n"+
		"\torder starshift before reverse_proxy\n\tstarshift {\n\t\tline 1\n\t}\n\tlog {\n\t\tlevel FATAL\n\t}\n}\n", admin, filepath.Join(dir, "storage"))
	text += fmt.Sprintf("http://shop.test:%d {\n\tlog {\n%s\t\tformat filter {\n\t\t\twrap json\n\t\t\tfields {\n"+
		"\t\t\t\trequest>headers delete\n\t\t\t\tresp_headers delete\n\t\t\t}\n\t\t}\n\t}\n"+
		"\thandle {\n\t\tlog_append project shop\n\t\tlog_append environment production\n\t\tlog_append service web\n"+
		"\t\tlog_append request_header.X-Request-Id {http.request.header.X-Request-Id}\n"+
		"\t\tlog_append response_header.X-Served-By {http.reverse_proxy.header.X-Served-By}\n"+
		"\t\treverse_proxy %s\n\t}\n}\n", port, output, backend)
	text += fmt.Sprintf("http://blog.test:%d {\n\tlog {\n%s\t\tformat filter {\n\t\t\twrap json\n\t\t\tfields {\n"+
		"\t\t\t\trequest>headers delete\n\t\t\t\tresp_headers delete\n"+
		"\t\t\t\trequest>remote_ip ip_mask {\n\t\t\t\t\tipv4 24\n\t\t\t\t\tipv6 48\n\t\t\t\t}\n"+
		"\t\t\t\trequest>client_ip ip_mask {\n\t\t\t\t\tipv4 24\n\t\t\t\t\tipv6 48\n\t\t\t\t}\n"+
		"\t\t\t\trequest>uri regexp \\?.*$ \"\"\n\t\t\t}\n\t\t}\n\t}\n"+
		"\thandle {\n\t\tlog_append project blog\n\t\tlog_append environment production\n\t\tlog_append service app\n\t\trespond \"blog\" 200\n\t}\n}\n", port, output)
	text += fmt.Sprintf("http://quiet.test:%d {\n\thandle {\n\t\trespond \"quiet\" 200\n\t}\n}\n", port)
	text += fmt.Sprintf(":%d {\n\trespond 421\n}\n", port)
	adapted, err := adapt(t, text)
	if err != nil {
		t.Fatalf("adapt: %v", err)
	}
	if err := caddy.Load([]byte(adapted), true); err != nil {
		t.Fatalf("load the configuration: %v", err)
	}
	t.Cleanup(func() {
		if err := caddy.Stop(); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	ask := func(host, path string) int {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		request.Header.Set("X-Request-Id", "r-1")
		request.Header.Set("Authorization", "Bearer secret")
		request.Header.Set("Cookie", "session=secret")
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("request for %s: %v", host, err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	for _, asked := range []struct{ host, path string }{{"shop.test", "/a?token=t1"}, {"blog.test", "/b?token=t2"}, {"quiet.test", "/"}, {"unknown.test", "/"}} {
		ask(asked.host, asked.path)
	}
	// The entries are written when each request has ended.
	var entries []map[string]any
	for len(entries) < 2 && ctx.Err() == nil {
		entries = readEntries(t, logFile)
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	entries = readEntries(t, logFile)
	if len(entries) != 2 {
		t.Fatalf("entries: got %d, want 2: one for each host name with an access log and none for quiet.test or an unknown host name: %v", len(entries), entries)
	}
	byHost := map[string]map[string]any{}
	for _, entry := range entries {
		request, _ := entry["request"].(map[string]any)
		host, _ := request["host"].(string)
		byHost[host] = entry
	}
	shop, blog := byHost["shop.test"], byHost["blog.test"]
	if shop == nil || blog == nil {
		t.Fatalf("entries: got %v, want one for shop.test and one for blog.test", entries)
	}
	raw, _ := json.Marshal(entries)
	if text := string(raw); strings.Contains(text, "secret") || strings.Contains(text, "Authorization") || strings.Contains(text, "Cookie") {
		t.Errorf("entries: got %s, want no request header and no credential", text)
	}
	request, _ := shop["request"].(map[string]any)
	for field, want := range map[string]any{"project": "shop", "environment": "production", "service": "web", "request_header.X-Request-Id": "r-1", "response_header.X-Served-By": "web-1", "status": float64(200)} {
		if shop[field] != want {
			t.Errorf("entry of shop.test: got %v for %s, want %v", shop[field], field, want)
		}
	}
	for _, field := range []string{"ts", "duration", "size"} {
		if _, found := shop[field]; !found {
			t.Errorf("entry of shop.test: got no %s, want it", field)
		}
	}
	for field, want := range map[string]any{"method": "GET", "uri": "/a?token=t1", "proto": "HTTP/1.1", "remote_ip": "127.0.0.1", "client_ip": "127.0.0.1"} {
		if request[field] != want {
			t.Errorf("request of the entry of shop.test: got %v for %s, want %v", request[field], field, want)
		}
	}
	if _, found := request["headers"]; found {
		t.Errorf("request of the entry of shop.test: got headers %v, want none", request["headers"])
	}
	request, _ = blog["request"].(map[string]any)
	for field, want := range map[string]any{"uri": "/b", "remote_ip": "127.0.0.0", "client_ip": "127.0.0.0", "service": nil} {
		if field == "service" {
			if blog["service"] != "app" {
				t.Errorf("entry of blog.test: got the service %v, want app", blog["service"])
			}
			continue
		}
		if request[field] != want {
			t.Errorf("request of the entry of blog.test: got %v for %s, want %v", request[field], field, want)
		}
	}
}

// readEntries returns the JSON objects of a log file, one on each line.
func readEntries(t *testing.T, file string) []map[string]any {
	t.Helper()
	handle, err := os.Open(file) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		return nil
	}
	defer handle.Close() //nolint:errcheck // The file is only read.
	var entries []map[string]any
	scanner := bufio.NewScanner(handle)
	for scanner.Scan() {
		var entry map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatalf("a line of the access log is no JSON object: %q: %v", scanner.Text(), err)
		}
		if logger, _ := entry["logger"].(string); strings.HasPrefix(logger, "http.log.access") {
			entries = append(entries, entry)
		}
	}
	return entries
}
