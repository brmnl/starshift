//go:build integration

package switchtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	// headerID carries the unique identifier of a request.
	headerID = "X-Switchtest-Id"
	// headerRelease carries the release identifier of the application
	// that produced a response.
	headerRelease = "X-Switchtest-Release"
	// headerChecksum carries the SHA-256 checksum of the response body.
	headerChecksum = "X-Switchtest-Checksum"
	// headerReceived carries the SHA-256 checksum of the request body as
	// the application received it.
	headerReceived = "X-Switchtest-Received"

	readyPath  = "/ready"
	eventsPath = "/events"
	socketPath = "/socket"
	echoPath   = "/echo"

	// readyBody is the body of the response to a passed readiness check.
	readyBody = "ok\n"

	// appPort is the port on which an application listens.
	appPort = 8080

	// responseSize is the size of a response body, and postSize the size
	// of the body of a POST request.
	responseSize = 2048
	postSize     = 16 * 1024

	// slowPercent is the share of responses that are slow.
	slowPercent = 5
)

// app is an application of the arrangement, A in one release or B. It
// runs in a container of its own.
type app struct {
	release string
	// slowShortest and slowLongest bound the duration of a slow response.
	slowShortest, slowLongest time.Duration
	// starting is the time until which the application answers every
	// request with status 503, as an application that is not ready does.
	starting time.Time

	// record receives one line for each request of the load: the time of
	// its arrival in nanoseconds since the epoch, and its identifier.
	mu     sync.Mutex
	record *os.File
}

// ServeApp runs an application of the harness. It is the whole program of
// the command in the directory app, which the harness starts in a
// container. It returns only when the application cannot start or serve:
// the harness ends an application by removing its container with force.
func ServeApp(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("app", flag.ContinueOnError)
	release := flags.String("release", "", "release identifier of the application")
	record := flags.String("record", "", "file that receives a line for each request")
	slowShortest := flags.Duration("slow-shortest", 0, "shortest duration of a slow response")
	slowLongest := flags.Duration("slow-longest", 0, "longest duration of a slow response")
	startup := flags.Duration("startup", 0, "time for which the application is not ready")
	if err := flags.Parse(args); err != nil {
		return err
	}
	started := time.Now()
	// Without a release of its own the application names the version of
	// the release that its container was created for, which starshift
	// gives every container of an application service (SVC-007): the
	// integration tests of the ingress deploy the application that way.
	if *release == "" {
		*release = os.Getenv("STARSHIFT_VERSION")
	}
	// An application that is given no file records no request.
	var file *os.File
	if *record != "" {
		var err error
		if file, err = os.OpenFile(*record, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
			return err
		}
	}
	a := &app{release: *release, slowShortest: *slowShortest, slowLongest: *slowLongest, starting: started.Add(*startup), record: file}
	mux := http.NewServeMux()
	mux.HandleFunc(readyPath, a.ready)
	mux.HandleFunc(eventsPath, a.events)
	mux.HandleFunc(socketPath, a.socket)
	mux.HandleFunc(echoPath, a.echo)
	mux.HandleFunc(echoPath+"/", a.echo)
	mux.HandleFunc("/", a.work)

	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp", ":"+strconv.Itoa(appPort))
	if err != nil {
		return err
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 30 * time.Second}
	return server.Serve(listener)
}

// ready answers the readiness check.
func (a *app) ready(w http.ResponseWriter, _ *http.Request) {
	if time.Now().Before(a.starting) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return
	}
	// A failed write shows in the check of the caller.
	_, _ = io.WriteString(w, readyBody)
}

// work answers a request of the load: it records the identifier, reads
// the body, waits if the response is a slow one, and answers with the
// release identifier and the checksums.
func (a *app) work(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get(headerID)
	w.Header().Set(headerRelease, a.release)
	if err := a.note(id); err != nil {
		http.Error(w, "record: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if time.Now().Before(a.starting) {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return
	}
	received, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*postSize))
	if err != nil {
		http.Error(w, "request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if delay := slowness(id, a.slowShortest, a.slowLongest); delay > 0 && !sleep(r.Context(), delay) {
		// The connection was closed. Nothing can be answered.
		return
	}
	body := responseBody(id)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set(headerChecksum, checksum(body))
	w.Header().Set(headerReceived, checksum(received))
	// A failed write means that the connection is gone, which the client
	// reports.
	_, _ = w.Write(body) //nolint:gosec // The body goes to the clients of the harness as application/octet-stream; no browser renders it.
}

// echo answers with the host name and the headers of the request as JSON,
// so that a test sees what the ingress passes on. The query can state for
// how long the response waits (wait) and for how long its body then
// arrives, one byte each second (stream).
func (a *app) echo(w http.ResponseWriter, r *http.Request) {
	var times [2]time.Duration
	for index, name := range []string{"wait", "stream"} {
		if value := r.FormValue(name); value != "" {
			var err error
			if times[index], err = time.ParseDuration(value); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	if !sleep(r.Context(), times[0]) {
		return
	}
	w.Header().Set(headerRelease, a.release)
	w.Header().Set("Content-Type", "application/json")
	controller := http.NewResponseController(w)
	for end := time.Now().Add(times[1]); time.Now().Before(end); {
		// White space before the document changes nothing of it.
		if _, err := io.WriteString(w, " "); err != nil || controller.Flush() != nil || !sleep(r.Context(), time.Second) {
			return
		}
	}
	// A failed write means that the connection is gone.
	_ = json.NewEncoder(w).Encode(map[string]any{"host": r.Host, "headers": r.Header})
}

// note records the arrival of the request with the given identifier. The
// line is written with one call, so that it is complete in the file when
// the container is removed with force.
func (a *app) note(id string) error {
	if a.record == nil {
		return nil
	}
	line := strconv.AppendInt(nil, time.Now().UnixNano(), 10)
	line = append(line, ' ')
	line = append(line, id...)
	line = append(line, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err := a.record.Write(line)
	return err
}

// events serves a server-sent event stream that never ends.
func (a *app) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(headerRelease, a.release)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	for {
		if _, err := io.WriteString(w, "data: tick\n\n"); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
		if !sleep(r.Context(), time.Second) {
			return
		}
	}
}

// slowness returns how long the response to the request with the given
// identifier is delayed: nothing for most requests, and a duration between
// the minimum and the maximum for the share slowPercent. It is derived
// from the identifier, so that it does not depend on the release.
func slowness(id string, minimum, maximum time.Duration) time.Duration {
	sum := sha256.Sum256([]byte(id))
	if binary.BigEndian.Uint32(sum[0:4])%100 >= slowPercent {
		return 0
	}
	fraction := float64(binary.BigEndian.Uint32(sum[4:8])) / float64(1<<32)
	return minimum + time.Duration(fraction*float64(maximum-minimum))
}

// responseBody returns the body of the response to the request with the
// given identifier: the identifier on a line, and filling bytes.
func responseBody(id string) []byte {
	body := make([]byte, 0, responseSize)
	body = append(body, id...)
	body = append(body, '\n')
	if len(body) < responseSize {
		body = append(body, bytes.Repeat([]byte{'.'}, responseSize-len(body))...)
	}
	return body
}

// checksum returns the SHA-256 checksum of the content in hexadecimal.
func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// sleep waits for the duration. It returns false when the context ended
// first.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// upstreamOf returns the address at which the ingress dials the
// application with the given upstream alias.
func upstreamOf(alias string) string {
	return fmt.Sprintf("%s:%d", alias, appPort)
}
