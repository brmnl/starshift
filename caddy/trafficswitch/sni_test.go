package trafficswitch

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
)

// The server option strict_sni_host of the generated main file makes the
// ingress answer a request over HTTPS whose Host header names another
// host name than the server name of its TLS connection with the status
// 421, also where both host names are sites of the same server with
// certificates of their own (F-1004; docs/spec/06-ingress.md, ING-026).
// Without the option the same request reaches the site that its Host
// header names.
//
// Spec: ING-026
func TestStrictSNIHost(t *testing.T) {
	for _, strict := range []bool{true, false} {
		t.Run(fmt.Sprintf("strict_%t", strict), func(t *testing.T) { strictSNIHost(t, strict) })
	}
}

// strictSNIHost runs Caddy with the server option strict_sni_host on or
// off and sends requests with server names and Host headers.
func strictSNIHost(t *testing.T, strict bool) {
	t.Helper()
	// Without the line the server has no such option: Caddy accepts only
	// "on" and "insecure_off" as its value.
	option := ""
	if strict {
		option = "\t\tstrict_sni_host on\n"
	}
	port, admin := freePort(t), freePort(t)
	storage := filepath.Join(t.TempDir(), "storage")
	// The global section is that of a generated main file, with the
	// administration endpoint and the storage of the test.
	text := fmt.Sprintf("{\n\tadmin 127.0.0.1:%d\n\tstorage file_system %s\n\tpersist_config off\n\tauto_https disable_redirects\n\tskip_install_trust\n"+
		"\tservers {\n\t\tprotocols h1 h2\n%s\t}\n"+
		"\torder starshift before reverse_proxy\n\tstarshift {\n\t\tline 1\n\t}\n\tlog {\n\t\tlevel FATAL\n\t}\n}\n", admin, storage, option)
	for _, host := range []string{"shop.test", "blog.test"} {
		text += fmt.Sprintf("https://%s:%d {\n\ttls internal\n\trespond %q 200\n}\n", host, port, host)
	}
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

	// ask sends one request over a new TLS connection with the server name
	// and the Host header given, and returns the status and the body.
	ask := func(ctx context.Context, serverName, host string) (int, string, error) {
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
			DisableKeepAlives: true,
			// The test trusts no root: the certificates come from the
			// internal authority of the Caddy of the test.
			TLSClientConfig: &tls.Config{ServerName: serverName, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // The test has no trust store with the root of the internal certificate authority.
		}}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/", port), nil)
		if err != nil {
			return 0, "", err
		}
		request.Host = host
		response, err := client.Do(request)
		if err != nil {
			return 0, "", err
		}
		defer response.Body.Close() //nolint:errcheck // The body was read.
		body, err := io.ReadAll(response.Body)
		return response.StatusCode, string(body), err
	}

	// The certificate of each name is issued in the background: the test
	// waits until a matching request for each of them is answered.
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	for _, name := range []string{"shop.test", "blog.test"} {
		for {
			status, body, err := ask(ctx, name, name)
			if err == nil && status == http.StatusOK && body == name {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("request with matching names: got the status %d, the body %q and the error %v, want 200 from %s within %s", status, body, err, name, patience)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	type request struct {
		name, serverName, host string
		status                 int
		body                   string
	}
	tests := []request{
		{"matching names", "blog.test", "blog.test", http.StatusOK, "blog.test"},
		{"host with the port", "shop.test", fmt.Sprintf("shop.test:%d", port), http.StatusOK, "shop.test"},
	}
	if strict {
		tests = append(tests,
			request{"host of another site", "shop.test", "blog.test", http.StatusMisdirectedRequest, ""},
			request{"host of no site", "shop.test", "other.test", http.StatusMisdirectedRequest, ""})
	} else {
		tests = append(tests, request{"host of another site", "shop.test", "blog.test", http.StatusOK, "blog.test"})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body, err := ask(ctx, tt.serverName, tt.host)
			if err != nil || status != tt.status || (tt.body != "" && body != tt.body) {
				t.Errorf("server name %s and Host %s: got the status %d, the body %q and the error %v, want %d %q", tt.serverName, tt.host, status, strings.TrimSpace(body), err, tt.status, tt.body)
			}
		})
	}
}
