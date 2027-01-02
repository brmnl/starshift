package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The server of "serve" answers as GitHub does for the addresses that the
// install script requests, listens on a loopback address only, and ends
// with its context.
//
// Spec: DST-045
func TestRunServe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, checksumFile), []byte("sums\n"), 0o600); err != nil {
		t.Fatalf("write: got error %v, want none", err)
	}
	if err := runServe(t.Context(), io.Discard, dir, "1.0.0", "192.0.2.1:0", time.Minute); err == nil || !strings.Contains(err.Error(), "no loopback address") {
		t.Errorf("runServe on 192.0.2.1: got error %v, want the refusal of an address that is not a loopback address", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- runServe(ctx, writer, dir, "1.0.0", "127.0.0.1:0", time.Minute)
		_ = writer.Close()
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		cancel()
		t.Fatalf("read the base address: got error %v, want a line", err)
	}
	base := strings.TrimSpace(line)
	go func() { _, _ = io.Copy(io.Discard, reader) }()

	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	tests := []struct {
		path     string
		status   int
		location string
		body     string
	}{
		{path: "/releases/latest", status: http.StatusFound, location: "/releases/tag/v1.0.0"},
		{path: "/releases/tag/v1.0.0", status: http.StatusOK},
		{path: "/releases/tag/v0.9.0", status: http.StatusNotFound},
		{path: "/releases/download/v1.0.0/checksums.txt", status: http.StatusOK, body: "sums\n"},
		{path: "/releases/download/v1.0.0/missing.txt", status: http.StatusNotFound},
		{path: "/releases/download/v0.9.0/checksums.txt", status: http.StatusNotFound},
		{path: "/releases/download/v1.0.0/../checksums.txt", status: http.StatusNotFound},
	}
	for _, tt := range tests {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+tt.path, nil)
		if err != nil {
			t.Fatalf("request: got error %v, want none", err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Errorf("GET %s: got error %v, want a response", tt.path, err)
			continue
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != tt.status || response.Header.Get("Location") != tt.location || (tt.body != "" && string(body) != tt.body) {
			t.Errorf("GET %s: got %d, location %q, body %q, want %d, location %q, body %q",
				tt.path, response.StatusCode, response.Header.Get("Location"), body, tt.status, tt.location, tt.body)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("runServe: got error %v, want none after the end of its context", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("runServe: did not end within 30s of the end of its context")
	}
}
