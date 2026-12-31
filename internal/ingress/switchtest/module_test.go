//go:build integration

package switchtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"time"
)

// ingressImage returns the image of the ingress for the mechanism byModule:
// the one that envImage names, or the one that it builds from the folder of
// the switch module.
func ingressImage(ctx context.Context) (string, error) {
	if image := os.Getenv(envImage); image != "" {
		if _, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{.Id}}", "--", image); err != nil {
			return "", fmt.Errorf("image of %s: %w", envImage, err)
		}
		return image, nil
	}
	if _, err := docker(ctx, buildTimeout, "build", "--quiet", "--tag", moduleImage, "--", moduleDir); err != nil {
		return "", fmt.Errorf("build of the image of the ingress: %w", err)
	}
	return moduleImage, nil
}

// describeImage names the image of the ingress container for the result,
// with the identifier under which the Docker Engine holds it.
func (s *server) describeImage(ctx context.Context) string {
	id, err := docker(ctx, commandTimeout, "inspect", "--format", "{{.Image}}", "--", s.ingress)
	if err != nil {
		return s.image
	}
	return fmt.Sprintf("%s (%s)", s.image, trimLine(id))
}

// trimLine returns a text without its final line feed.
func trimLine(text string) string {
	for len(text) > 0 && (text[len(text)-1] == '\n' || text[len(text)-1] == '\r') {
		text = text[:len(text)-1]
	}
	return text
}

// moduleTarget is a target in an answer of the switch module.
type moduleTarget struct {
	ID       string `json:"id"`
	Upstream string `json:"upstream"`
	Leases   int    `json:"leases"`
}

// moduleURL returns the address of a request to the switch module for a
// site. The names and the values are texts of the harness and identities
// that the module gave, which need no escape.
func moduleURL(request, name string, parameters ...string) string {
	address := fmt.Sprintf("http://%s/starshift/%s?app=%s&service=%s", adminAddress, request, moduleApp, name)
	for i := 0; i+1 < len(parameters); i += 2 {
		address += "&" + parameters[i] + "=" + parameters[i+1]
	}
	return address
}

// load asks the switch module to load the pointer file of a site and checks
// the confirmation: the answer names the alias of the file as the current
// target. A request without an answer is sent again until loadTimeout has
// passed (ING-030). The identity of the target that the load replaced is
// kept for the drain.
func (s *server) load(ctx context.Context, entry site) error {
	alias, _, err := net.SplitHostPort(entry.upstream)
	if err != nil {
		return err
	}
	var out string
	for deadline := time.Now().Add(loadTimeout); ; {
		out, err = docker(ctx, commandTimeout, "exec", "--", s.ingress,
			"wget", "-q", "-O", "-", "-T", "20", "--post-data", "", moduleURL("load", entry.name))
		if err == nil {
			break
		}
		if time.Now().After(deadline) || !sleep(ctx, 200*time.Millisecond) {
			return err
		}
	}
	var answer struct {
		Module struct {
			Line int `json:"line"`
		} `json:"module"`
		Current  moduleTarget  `json:"current"`
		Replaced *moduleTarget `json:"replaced"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		return fmt.Errorf("answer of the module: %w", err)
	}
	if answer.Module.Line != moduleLine {
		return fmt.Errorf("line of the module: got %d, want %d", answer.Module.Line, moduleLine)
	}
	if answer.Current.Upstream != alias {
		return fmt.Errorf("current target: got %q, want %q", answer.Current.Upstream, alias)
	}
	delete(s.replaced, entry.name)
	if answer.Replaced != nil {
		s.replaced[entry.name] = answer.Replaced.ID
	}
	return nil
}

// awaitIdle asks the switch module whether the target that the last load of
// a site replaced still serves a request, with waits of idleWait, until the
// answer is that it is idle or until the timeout (ING-032). It returns the
// number of requests that are left. An answer that cannot be read lasts the
// full timeout.
func (s *server) awaitIdle(ctx context.Context, name string, timeout time.Duration) (int, error) {
	target, found := s.replaced[name]
	if !found {
		// The load replaced nothing, so nothing is to be drained.
		return 0, nil
	}
	left := 0
	for deadline := time.Now().Add(timeout); ; {
		wait := min(idleWait, max(0, time.Until(deadline))).Round(time.Millisecond)
		out, err := docker(ctx, commandTimeout+idleWait, "exec", "--", s.ingress,
			"wget", "-q", "-O", "-", "-T", "20", moduleURL("idle", name, "target", target, "wait", wait.String()))
		var answer struct {
			Idle   bool `json:"idle"`
			Leases int  `json:"leases"`
		}
		if err == nil {
			err = json.Unmarshal([]byte(out), &answer)
		}
		if err == nil {
			if answer.Idle {
				return 0, nil
			}
			left = answer.Leases
		}
		if !time.Now().Before(deadline) {
			return left, nil
		}
		// A question that failed is not repeated at once.
		if err != nil && !sleep(ctx, time.Second) {
			return left, context.Cause(ctx)
		}
		if ctx.Err() != nil {
			return left, context.Cause(ctx)
		}
	}
}
