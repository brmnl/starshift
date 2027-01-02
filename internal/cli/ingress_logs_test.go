package cli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// ingressLogServer returns a model server as the command reaches it, with
// one container of the name and the labels that wrote three lines.
func ingressLogServer(t *testing.T, server, container string, labels map[string]string) *watched {
	t.Helper()
	const image = "registry.example.com/caddy@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	host := model.New(t, model.NewClock(), model.Options{})
	host.AddImage(model.Image{Process: model.Process{Output: []string{"one", "two", "three"}}}, image)
	id, err := host.ContainerCreate(t.Context(), engine.ContainerSpec{Name: container, Image: image, Labels: labels})
	if err != nil {
		t.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if err := host.ContainerStart(t.Context(), id); err != nil {
		t.Fatalf("ContainerStart: got %v, want no error", err)
	}
	s := &watched{contact: &contact{server: inventory.Server{Name: server}}, link: operations.Link{Engine: host}}
	s.held = s.deployServer()
	return s
}

// The command reads the log of the ingress container of each server, and
// of no other container: one that only carries the label of the ingress is
// not the ingress. A server without an ingress container ends the command
// with exit class 4 and a server that cannot be read with 1, also where
// another one has no ingress. The lines of the other servers are printed.
//
// Spec: ING-045
func TestIngressLogs_Servers(t *testing.T) {
	t.Parallel()
	labels := map[string]string{ingress.LabelComponent: ingress.ComponentIngress}
	tests := []struct {
		name    string
		options logsOptions
		missing bool
		broken  bool
		want    string
		class   exit.Class
		codes   []exit.Code
	}{
		{name: "two_servers", options: logsOptions{tail: 2}, want: "web1 | two\nweb1 | three\nweb2 | two\nweb2 | three\n"},
		// Case ING-045-3.
		{
			name: "server_without_an_ingress", options: logsOptions{tail: 1}, missing: true,
			want: "web1 | three\nweb2 | three\n", class: exit.Refused, codes: []exit.Code{exit.IngressNotInstalled},
		},
		{
			name: "server_that_cannot_be_read", options: logsOptions{tail: 1}, missing: true, broken: true,
			want: "web1 | three\nweb2 | three\n", class: exit.Failed, codes: []exit.Code{exit.IngressNotInstalled, exit.LogsReadFailed},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			servers := []*watched{
				ingressLogServer(t, "web1", ingress.ContainerName, labels),
				ingressLogServer(t, "web2", ingress.ContainerName, labels),
			}
			if test.missing {
				servers = append(servers, ingressLogServer(t, "web3", "another", labels))
			}
			if test.broken {
				broken := ingressLogServer(t, "web4", ingress.ContainerName, labels)
				broken.link.Engine = unlisted{Engine: broken.link.Engine}
				servers = append(servers, broken)
			}
			var stdout, stderr bytes.Buffer
			cmd := commandNamedOrFail(t, commandIngressLogs)
			l := &logsRun{
				a: &app{
					inv: Invocation{Stdout: &stdout, Stderr: &stderr}, messages: output.NewMessages(&stderr, output.Settings{}),
					line: line{command: &cmd},
				},
				options: test.options, sink: &logSink{out: &stdout},
			}
			if err := l.ingresses(t.Context(), servers); err != nil {
				t.Fatalf("read: got %v, want no error", err)
			}
			err := l.end(t.Context(), servers)
			class := exit.Success
			var reported *reportedError
			if errors.As(err, &reported) {
				class = reported.class
			} else if err != nil {
				t.Fatalf("end: got %v, want an error that was reported", err)
			}
			if class != test.class || stdout.String() != test.want {
				t.Errorf("command: got the exit class %d and\n%swant %d and\n%s", class, stdout.String(), test.class, test.want)
			}
			var codes []exit.Code
			for _, server := range servers {
				if server.err != nil {
					codes = append(codes, server.err.Code)
				}
			}
			if !slices.Equal(codes, test.codes) {
				t.Errorf("errors of the servers: got %q, want %q", codes, test.codes)
			}
			if test.missing && !strings.Contains(stderr.String(), "the server web3 has no ingress container") {
				t.Errorf("standard error: got %q, want the server without an ingress", stderr.String())
			}
		})
	}
}

// unlisted is an engine that does not list its containers.
type unlisted struct{ engine.Engine }

func (unlisted) ContainerList(context.Context, map[string]string) ([]engine.ContainerSummary, error) {
	return nil, errors.New("the engine does not answer")
}

// Options that contradict each other, and options that the command does
// not accept, are refused before a server is contacted.
//
// Spec: ING-045, OPR-017, CLI-008
func TestIngressLogs_UsageErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want exit.Code
	}{
		{"until_with_follow", []string{"--until", "5m", "--follow"}, exit.UsageConflictingOptions},
		{"since_later_than_until", []string{"--since", "5m", "--until", "10m"}, exit.UsageConflictingOptions},
		{"tail_that_is_a_word", []string{"--tail", "some"}, exit.UsageInvalidValue},
		{"since_that_is_no_time", []string{"--since", "yesterday"}, exit.UsageInvalidValue},
		{"services", []string{"--services", "web"}, exit.UsageOptionNotApplicable},
		{"output", []string{"--output", "json"}, exit.UsageOptionNotApplicable},
		{"argument", []string{"web"}, exit.UsageUnexpectedArgument},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, nil)
			got := s.run(invocation{args: append([]string{"ingress", "logs"}, test.args...), env: isolated()})
			if got.class != exit.Usage || codeOf(got.err) != string(test.want) || len(s.contacted()) != 0 {
				t.Errorf("run: got the exit class %d, the code %q and the servers %q, want %d, %q and none\nstandard error: %s", got.class, codeOf(got.err), s.contacted(), exit.Usage, test.want, got.stderr)
			}
		})
	}
}
