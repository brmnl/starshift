package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

const (
	// installScript is the install script of DST-045: the file of the
	// repository that every release carries unchanged.
	installScript = "install.sh"
	// serveShutdown bounds the end of the server of "serve".
	serveShutdown = 5 * time.Second
)

// releaseServer answers as the releases of the repository on GitHub do,
// for the addresses that install.sh requests below its base address:
// releases/latest leads to releases/tag/v<latest>, and
// releases/download/v<version>/<file> is a file of that release. It
// stands in for GitHub in the tests of the install script (DST-045).
type releaseServer struct {
	// latest is the version to which releases/latest leads, or "" when
	// the repository has no release.
	latest string
	// releases holds the files of each version.
	releases map[string]fs.FS
	// requests, when it is not nil, receives the path of every request.
	requests func(string)
}

func (s releaseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.requests != nil {
		s.requests(r.URL.Path)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	switch {
	case p == "/releases/latest":
		if s.latest == "" {
			http.Redirect(w, r, "/releases", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/releases/tag/v"+s.latest, http.StatusFound)
	case p == "/releases":
		_, _ = io.WriteString(w, "releases\n")
	case strings.HasPrefix(p, "/releases/tag/v"):
		if _, found := s.releases[strings.TrimPrefix(p, "/releases/tag/v")]; !found {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "release\n")
	case strings.HasPrefix(p, "/releases/download/v"):
		version, name, found := strings.Cut(strings.TrimPrefix(p, "/releases/download/v"), "/")
		files, known := s.releases[version]
		if !found || !known || !fs.ValidPath(name) || strings.Contains(name, "/") {
			http.NotFound(w, r)
			return
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(content))
	default:
		http.NotFound(w, r)
	}
}

// runServe serves the files of a release in dir, as the release version
// and the latest release, on a loopback address, and prints the base
// address for install.sh. It ends when ctx ends or after limit.
func runServe(ctx context.Context, out io.Writer, dir, version, addr string, limit time.Duration) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("-dir is needed")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("-addr: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("-addr: %s is no loopback address", host)
	}
	if _, err := os.Stat(dir); err != nil { //nolint:gosec // The folder is an argument of the person who runs the command.
		return fmt.Errorf("-dir: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           releaseServer{latest: version, releases: map[string]fs.FS{version: os.DirFS(dir)}},
		ReadHeaderTimeout: 10 * time.Second,
	}
	if _, err := fmt.Fprintf(out, "http://%s\n", listener.Addr()); err != nil {
		_ = listener.Close()
		return err
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, stop := context.WithTimeout(context.WithoutCancel(ctx), serveShutdown)
	defer stop()
	if err := server.Shutdown(shutdown); err != nil {
		return err
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
