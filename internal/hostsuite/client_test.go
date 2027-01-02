package hostsuite

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The suite ends starshift at a known point of a run without a seam in the
// program: the program runs as it was built, and the test binary stands in
// for its OpenSSH client under the name of the client, first in PATH. The
// stand-in passes everything on to the real client, except one request to
// the engine: the removal of the container that the file removalFile
// names. It holds that request back and creates heldFile. starshift then
// waits for an answer, and the test ends it there.
const (
	clientProgram = "ssh"
	// realFile holds the path of the real client, removalFile the
	// identifier of a container, and heldFile the request that was held
	// back. All lie in the folder of the stand-in.
	realFile    = "real"
	removalFile = "removal"
	heldFile    = "held"
	// engineSession is in the command line of a session that carries the
	// requests to the engine.
	engineSession = " system dial-stdio"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == clientProgram {
		code, err := standIn(filepath.Dir(os.Args[0]), os.Args[1:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "stand-in of the OpenSSH client:", err)
		}
		os.Exit(code) //nolint:forbidigo // The process stands in for the OpenSSH client, whose exit status starshift reads.
	}
	m.Run()
}

// standIn acts as the OpenSSH client and returns its exit status.
func standIn(folder string, arguments []string) (int, error) {
	const failed = 255
	program, err := os.ReadFile(filepath.Join(folder, realFile)) //nolint:gosec // The folder is the one that the suite made for the stand-in.
	if err != nil {
		return failed, err
	}
	if len(arguments) == 0 || !strings.Contains(arguments[len(arguments)-1], engineSession) {
		// The process becomes the real client.
		return failed, syscall.Exec(string(program), append([]string{clientProgram}, arguments...), os.Environ()) //nolint:gosec // The program is the client that the suite found.
	}
	container, err := os.ReadFile(filepath.Join(folder, removalFile)) //nolint:gosec // As above.
	if err != nil {
		return failed, err
	}
	client := exec.Command(string(program), arguments...) //nolint:gosec,noctx // The program is the client that the suite found, and it lives as long as the stand-in.
	client.Stdout, client.Stderr = os.Stdout, os.Stderr
	stdin, err := client.StdinPipe()
	if err != nil {
		return failed, err
	}
	if err := client.Start(); err != nil {
		return failed, err
	}
	request, err := forward(stdin, os.Stdin, string(container))
	if request != "" {
		if err := os.WriteFile(filepath.Join(folder, heldFile), []byte(request), 0o600); err != nil { //nolint:gosec // As above.
			return failed, err
		}
		// Standard input ends when starshift has ended. Nothing more
		// reaches the server.
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = client.Process.Kill()
		_ = client.Wait()
		return failed, nil
	}
	if err := errors.Join(err, stdin.Close()); err != nil {
		_ = client.Process.Kill()
		_ = client.Wait()
		return failed, err
	}
	if err := client.Wait(); err != nil {
		if client.ProcessState.Exited() {
			return client.ProcessState.ExitCode(), nil
		}
		return failed, err
	}
	return 0, nil
}

// forward copies the requests of an HTTP client until they end, or until
// one of them removes the container. It returns the first line of that
// request, of which it has written nothing.
func forward(to io.Writer, from io.Reader, container string) (removal string, err error) {
	const method = "DELETE /"
	// pending is what was read and not written: a possible beginning of a
	// request that removes something.
	var pending []byte
	chunk := make([]byte, 32<<10)
	for {
		n, readErr := from.Read(chunk)
		pending = append(pending, chunk[:n]...)
		for {
			start := bytes.Index(pending, []byte(method))
			ready := start
			if start < 0 {
				ready = len(pending) - beginning(pending, method)
			}
			if _, err := to.Write(pending[:ready]); err != nil {
				return "", err
			}
			pending = pending[ready:]
			if start < 0 {
				break
			}
			line, _, complete := bytes.Cut(pending, []byte("\r\n"))
			if !complete {
				break
			}
			if strings.Contains(string(line), "/containers/"+container+"?") || strings.Contains(string(line), "/containers/"+container+" ") {
				return string(line), nil
			}
			if _, err := to.Write(line); err != nil {
				return "", err
			}
			pending = pending[len(line):]
		}
		if readErr != nil {
			if _, err := to.Write(pending); err != nil {
				return "", err
			}
			if errors.Is(readErr, io.EOF) {
				return "", nil
			}
			return "", readErr
		}
	}
}

// beginning returns how many bytes at the end of data are the beginning
// of text, without being all of it.
func beginning(data []byte, text string) int {
	for n := min(len(data), len(text)-1); n > 0; n-- {
		if string(data[len(data)-n:]) == text[:n] {
			return n
		}
	}
	return 0
}

// pieces reads a text in pieces of a fixed size.
type pieces struct {
	rest string
	size int
}

func (p *pieces) Read(to []byte) (int, error) {
	if p.rest == "" {
		return 0, io.EOF
	}
	n := copy(to, p.rest[:min(p.size, len(p.rest))])
	p.rest = p.rest[n:]
	return n, nil
}

// The stand-in passes every byte on up to the request that removes the
// named container, however the requests are divided, and nothing of that
// request.
func TestForward(t *testing.T) {
	const (
		container = "0123abcd"
		before    = "POST /v1.52/containers/" + container + "/stop HTTP/1.1\r\nHost: docker\r\n\r\n"
		other     = "DELETE /v1.52/containers/ffff0000?force=1 HTTP/1.1\r\nHost: docker\r\n\r\n"
		longer    = "DELETE /v1.52/containers/" + container + "ff?force=1 HTTP/1.1\r\nHost: docker\r\n\r\n"
		line      = "DELETE /v1.52/containers/" + container + "?force=1&v=1 HTTP/1.1"
		after     = "\r\nHost: docker\r\n\r\nGET /v1.52/info HTTP/1.1\r\n\r\n"
	)
	tests := []struct {
		name, input, written, held string
	}{
		{"removal", before + other + longer + line + after, before + other + longer, line},
		{"no_removal", before + other + longer, before + other + longer, ""},
		{"plain_path", "DELETE /containers/" + container + " HTTP/1.1\r\n\r\n", "", "DELETE /containers/" + container + " HTTP/1.1"},
		{"line_that_does_not_end", before + "DELETE /v1.52/con", before + "DELETE /v1.52/con", ""},
		{"beginning_at_the_end", before + "DELE", before + "DELE", ""},
		{"nothing", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, size := range []int{1, 7, 64, 32 << 10} {
				var to strings.Builder
				held, err := forward(&to, &pieces{rest: tt.input, size: size}, container)
				if err != nil || held != tt.held || to.String() != tt.written {
					t.Errorf("pieces of %d bytes: got the request %q, error %v and written %q, want %q, none and %q", size, held, err, to.String(), tt.held, tt.written)
				}
			}
		})
	}
}
