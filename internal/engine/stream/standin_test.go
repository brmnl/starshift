package stream

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// apiVersion is the highest API version that the stand-in states.
const apiVersion = "1.57"

// reply is the answer of the stand-in to one request.
type reply struct {
	status int
	// kind is the media type of the body. Empty means JSON.
	kind string
	body string
	// header holds further headers of the answer.
	header map[string]string
	// raw replaces the status, the headers and the body: the bytes of the
	// answer as the stand-in writes them.
	raw string
	// silent makes a stand-in that reads the request and answers nothing.
	silent bool
	// after delays the answer until it is closed.
	after chan struct{}
	// hold keeps the stream open after the answer, until it is closed or
	// the client closes the stream.
	hold chan struct{}
}

// standin stands for the engine of a server: every stream that its
// dialler opens is served by a goroutine that reads one request and
// writes the recorded answer to it. It counts its streams.
type standin struct {
	t *testing.T

	mu      sync.Mutex
	replies map[string]reply
	// requests holds each request as its method and its path without the
	// API version, and headers, bodies and queries the headers, the body
	// and the parameters of each. inputs holds what followed each request
	// on its stream.
	requests []string
	paths    []string
	headers  []http.Header
	bodies   []string
	queries  []url.Values
	inputs   []string
	opened   int
	open     int
	most     int
	work     sync.WaitGroup
}

// newStandin returns a stand-in with the given answers, by the method and
// the path of a request without its API version, such as
// "GET /containers/json". It answers the negotiation of the API version
// itself. The test fails when a stream is still open at its end.
func newStandin(t *testing.T, replies map[string]reply) *standin {
	t.Helper()
	s := &standin{t: t, replies: replies}
	t.Cleanup(func() {
		s.work.Wait()
		if _, open, _ := s.streams(); open != 0 {
			t.Errorf("streams of the stand-in at the end of the test: got %d open, want none", open)
		}
	})
	return s
}

// engine returns an Engine whose dialler is the stand-in. It is closed
// with the test.
func (s *standin) engine() *Engine {
	s.t.Helper()
	e, err := New(s.dial)
	if err != nil {
		s.t.Fatalf("New: got %v, want an engine", err)
	}
	s.t.Cleanup(func() {
		if err := e.Close(); err != nil {
			s.t.Errorf("Close: got %v, want no error", err)
		}
	})
	return e
}

// streams returns the number of streams that were opened, that are open,
// and the highest number that were open at the same time.
func (s *standin) streams() (opened, open, most int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opened, s.open, s.most
}

// sent returns the requests that arrived, without the negotiation of the
// API version.
func (s *standin) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sent []string
	for _, request := range s.requests {
		if !strings.HasSuffix(request, pingPath) {
			sent = append(sent, request)
		}
	}
	return sent
}

// count returns the number of requests that arrived with the method and
// the path.
func (s *standin) count(request string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, got := range s.requests {
		if got == request {
			n++
		}
	}
	return n
}

// received is one request as it arrived at the stand-in.
type received struct {
	header http.Header
	body   string
	query  url.Values
}

// last returns the last request that arrived with the method and the path.
// The test fails when none arrived.
func (s *standin) last(request string) received {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.requests) - 1; i >= 0; i-- {
		if s.requests[i] == request {
			return received{header: s.headers[i], body: s.bodies[i], query: s.queries[i]}
		}
	}
	s.t.Fatalf("requests of the stand-in: got %q, want %q among them", s.requests, request)
	return received{}
}

// dial opens a stream to the stand-in.
func (s *standin) dial(ctx context.Context) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	s.mu.Lock()
	s.opened++
	s.open++
	s.most = max(s.most, s.open)
	s.mu.Unlock()
	gone := make(chan struct{})
	s.work.Go(func() { s.serve(toServer, fromServer, gone) })
	return &pipeStream{standin: s, read: toClient, write: fromClient, gone: gone}, nil
}

// serve reads one request and writes its answer. gone is closed when the
// client has closed the stream.
func (s *standin) serve(in *io.PipeReader, out *io.PipeWriter, gone <-chan struct{}) {
	defer func() {
		_ = out.Close()
		_ = in.Close()
	}()
	reader := bufio.NewReader(in)
	request, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	var body []byte
	if request.Header.Get("Upgrade") == "" {
		// The body of a request that takes over its connection is read
		// with the request; what follows it is the input of the process.
		body, _ = io.ReadAll(request.Body)
	}
	path := request.URL.Path
	if rest, versioned := strings.CutPrefix(path, "/v"+apiVersion); versioned {
		path = rest
	}
	key := request.Method + " " + path
	s.mu.Lock()
	s.requests = append(s.requests, key)
	s.paths = append(s.paths, request.URL.Path)
	s.headers = append(s.headers, request.Header.Clone())
	s.bodies = append(s.bodies, string(body))
	s.queries = append(s.queries, request.URL.Query())
	answer, known := s.replies[key]
	s.mu.Unlock()
	// What follows the request is the input of a process. It is read to
	// its end, so that the client never waits for a reader.
	s.work.Go(func() {
		input, _ := io.ReadAll(reader)
		s.mu.Lock()
		s.inputs = append(s.inputs, string(input))
		s.mu.Unlock()
	})
	switch {
	case path == pingPath && !known:
		answer = reply{status: http.StatusOK, kind: "text/plain", header: map[string]string{"Api-Version": apiVersion}}
	case !known:
		answer = reply{status: http.StatusInternalServerError, body: `{"message":"the stand-in has no answer for ` + key + `"}`}
	}
	if answer.silent {
		wait(answer.hold, gone)
		return
	}
	if answer.after != nil {
		select {
		case <-answer.after:
		case <-gone:
			return
		}
	}
	if answer.raw != "" {
		_, _ = io.WriteString(out, answer.raw)
	} else {
		response := http.Response{
			StatusCode:    answer.status,
			ProtoMajor:    1,
			ProtoMinor:    1,
			Header:        http.Header{},
			Body:          io.NopCloser(strings.NewReader(answer.body)),
			ContentLength: int64(len(answer.body)),
			Request:       request,
		}
		kind := answer.kind
		if kind == "" {
			kind = "application/json"
		}
		response.Header.Set("Content-Type", kind)
		for name, value := range answer.header {
			response.Header.Set(name, value)
		}
		_ = response.Write(out)
	}
	if answer.hold != nil {
		wait(answer.hold, gone)
	}
}

// wait returns when one of the two channels is closed. A nil channel is
// never closed.
func wait(hold, gone <-chan struct{}) {
	select {
	case <-hold:
	case <-gone:
	}
}

// pipeStream is the client end of a stream to the stand-in.
type pipeStream struct {
	standin *standin
	read    *io.PipeReader
	write   *io.PipeWriter
	gone    chan struct{}
	once    sync.Once
}

func (p *pipeStream) Read(b []byte) (int, error)  { return p.read.Read(b) }
func (p *pipeStream) Write(b []byte) (int, error) { return p.write.Write(b) }
func (p *pipeStream) CloseWrite() error           { return p.write.Close() }

func (p *pipeStream) Close() error {
	p.once.Do(func() {
		close(p.gone)
		_ = p.write.Close()
		_ = p.read.Close()
		p.standin.mu.Lock()
		p.standin.open--
		p.standin.mu.Unlock()
	})
	return nil
}

// frame returns one frame of a multiplexed stream.
func frame(stream byte, content string) string {
	return header(stream, uint32(len(content))) + content //nolint:gosec // The content of a frame of a test is far shorter than 4 GiB.
}

// upgraded returns the bytes of an answer that takes over its connection
// and carries the content as a multiplexed stream.
func upgraded(content string) string {
	return "HTTP/1.1 101 UPGRADED\r\nContent-Type: " + multiplexed + "\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n" + content
}
