//go:build integration

package testserver_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/testserver"
)

// dial is the command line of a session that passes its streams to the
// socket of the engine of the server.
const dial = "docker system dial-stdio"

// missing is an identifier that no object of the engine has.
const missing = "0000000000000000000000000000000000000000000000000000000000000000"

// answersScript creates what the requests of TestAnswers name: a network,
// a container that was never started and a container that runs. The image
// is made from a program of the server and the libraries that it loads, so
// no registry is contacted.
const answersScript = `set -eu
libraries="$(ldd /usr/bin/sleep | grep -o '/[^ ]*' | sed 's|^/||')"
tar -c -h -C / usr/bin/sleep $libraries | docker import - answers > /dev/null
docker network create answers > /dev/null
docker container create --name answers answers /usr/bin/sleep 600 > /dev/null
docker container run --detach --name answers-running answers /usr/bin/sleep 600 > /dev/null
`

// TestAnswers records what Docker Engine answers to a request that names a
// container or a network which does not exist. The facts F-740 to F-748 of
// docs/design/assumptions.md state these answers, and the model server
// gives them. The test observes the engine, not starshift, and so carries
// no requirement mark.
func TestAnswers(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		kind   string
		// status and message are the answer of the engine.
		status  int
		message string
	}{
		{name: "inspect", method: http.MethodGet, path: "/containers/" + missing + "/json", status: 404, message: "No such container: " + missing},
		{
			name: "update", method: http.MethodPost, path: "/containers/" + missing + "/update",
			body: `{"RestartPolicy":{"Name":"no"}}`, kind: "application/json", status: 404, message: "No such container: " + missing,
		},
		{name: "wait", method: http.MethodPost, path: "/containers/" + missing + "/wait", status: 404, message: "No such container: " + missing},
		{
			name: "logs", method: http.MethodGet, path: "/containers/" + missing + "/logs?stdout=1&stderr=1&tail=200",
			status: 404, message: "No such container: " + missing,
		},
		{name: "path_status", method: http.MethodHead, path: "/containers/" + missing + "/archive?path=/run", status: 404},
		{
			name: "upload", method: http.MethodPut, path: "/containers/" + missing + "/archive?path=/run",
			kind: "application/x-tar", status: 404, message: "No such container: " + missing,
		},
		{
			name: "connect_of_a_running_container_to_an_unknown_network", method: http.MethodPost, path: "/networks/" + missing + "/connect",
			body: `{"Container":"answers-running"}`, kind: "application/json", status: 404, message: "network " + missing + " not found",
		},
		{
			name: "connect_of_a_container_that_does_not_run_to_an_unknown_network", method: http.MethodPost, path: "/networks/" + missing + "/connect",
			body: `{"Container":"answers"}`, kind: "application/json", status: 200,
		},
		{
			name: "connect_of_an_unknown_container_to_an_unknown_network", method: http.MethodPost, path: "/networks/" + missing + "/connect",
			body: `{"Container":"` + missing + `"}`, kind: "application/json", status: 404, message: "No such container: " + missing,
		},
		{
			name: "connect_of_an_unknown_container", method: http.MethodPost, path: "/networks/answers/connect",
			body: `{"Container":"` + missing + `"}`, kind: "application/json", status: 404, message: "No such container: " + missing,
		},
	}
	for _, engine := range []string{testserver.EngineMinimum, testserver.EngineNewest} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			client := newClient(t, testserver.Start(ctx, t, engine))
			client.script(ctx, t, answersScript)
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					status, content := client.request(ctx, t, tt.method, tt.path, tt.kind, tt.body)
					message := messageOf(t, content)
					t.Logf("%s %s: status %d, message %q", tt.method, tt.path, status, message)
					if status != tt.status || message != tt.message {
						t.Errorf("answer: got status %d and message %q, want status %d and message %q", status, message, tt.status, tt.message)
					}
				})
			}
			// What the answer 200 for a network that does not exist left
			// in the container that does not run.
			t.Run("networks_of_the_container_that_does_not_run", func(t *testing.T) {
				status, content := client.request(ctx, t, http.MethodGet, "/containers/answers/json", "", "")
				var inspected struct {
					NetworkSettings struct {
						Networks map[string]json.RawMessage
					}
				}
				if err := json.Unmarshal(content, &inspected); err != nil || status != http.StatusOK {
					t.Fatalf("inspect the container: got status %d and %v, want the container", status, err)
				}
				if _, recorded := inspected.NetworkSettings.Networks[missing]; !recorded {
					t.Errorf("networks of the container: got %v, want an entry for the network that does not exist", inspected.NetworkSettings.Networks)
				}
			})
		})
	}
}

// request sends one request to the engine of the server, over a session
// that passes its streams to the socket of the engine, and returns the
// status and the body of the answer.
func (c *client) request(ctx context.Context, t *testing.T, method, path, kind, body string) (status int, content []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, sshTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, "http://engine"+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("form the request: %v", err)
	}
	request.Close = true
	if kind != "" {
		request.Header.Set("Content-Type", kind)
	}
	var wire bytes.Buffer
	if err := request.Write(&wire); err != nil {
		t.Fatalf("write the request: %v", err)
	}

	cmd := c.command(ctx, c.options(), dial)
	var stderr diagnostics
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open the input of the session: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open the output of the session: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the session: %v", err)
	}
	// The input stays open until the answer was read: the engine answers
	// a request whose client has gone with the status 499.
	if _, err := stdin.Write(wire.Bytes()); err != nil {
		t.Fatalf("send the request: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(stdout), request)
	if err != nil {
		t.Fatalf("read the answer of the engine: %v\nerror output:\n%s", err, stderr.String())
	}
	content, err = io.ReadAll(io.LimitReader(response.Body, 1<<16))
	if closeErr := response.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("read the body of the answer: %v", err)
	}
	// The session ends when its input has ended and the engine has closed
	// the connection. How it ends says nothing about the answer.
	_ = stdin.Close()
	_ = cmd.Wait()
	return response.StatusCode, content
}

// messageOf returns the message of an error answer of the engine, or the
// empty string for an answer without a body.
func messageOf(t *testing.T, content []byte) string {
	t.Helper()
	var answer struct {
		Message string `json:"message"`
	}
	if len(bytes.TrimSpace(content)) > 0 {
		if err := json.Unmarshal(content, &answer); err != nil {
			t.Fatalf("decode the body %q of the answer: %v", content, err)
		}
	}
	return answer.Message
}
