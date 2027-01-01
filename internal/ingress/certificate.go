package ingress

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// certificateAddress is the address in the ingress container at which
// the ingress serves HTTPS: its container port (ING-005).
const certificateAddress = "127.0.0.1:443"

// certificateTimeout limits one certificate check.
const certificateTimeout = 5 * time.Second

// logTail is the number of lines of the log of the ingress container that
// are read for the issuance errors of a host name.
const logTail = 2000

// Certificate reports whether the ingress holds, for a host name of the
// mode auto, a certificate that names it, whose validity period includes
// the current time and whose chain leads to a trusted root
// (docs/spec/07-tls-and-request-handling.md, TLS-005). The subcommand
// starshift-probe of the switch module makes one TLS handshake with the
// HTTPS port of the ingress inside its container for the host name and
// verifies the certificate against the root certificates of the
// container: it is determined on the server, not by a connection from the
// operator machine. Where the certificate authority of a test names a
// root certificate (ACME), the check trusts that root as well. It returns
// why no certificate is held.
func (s *Server) Certificate(ctx context.Context, container, host string) (bool, string, error) {
	arguments := []string{"--address", certificateAddress, "--certificate", host}
	if root := s.ACME.root(); root != "" {
		arguments = append(arguments, "--root", root)
	}
	read, err := s.runProbe(ctx, container, certificateTimeout, arguments...)
	switch {
	case err != nil:
		return false, "", err
	case read.Certificate == nil:
		return false, "", fmt.Errorf("caddy %s wrote no result of the certificate check", probeProgram)
	}
	return *read.Certificate, read.Error, nil
}

// IssuanceErrors returns at most limit of the most recent errors of the
// issuance of a certificate for a host name, as the log of the ingress
// container holds them (TLS-005): the messages of the level error whose
// identifier names the host name, the newest last.
func (s *Server) IssuanceErrors(ctx context.Context, container, host string, limit int) ([]string, error) {
	requestCtx, cancel := s.deadline(ctx)
	defer cancel()
	data, err := s.Engine.ContainerLogs(requestCtx, container, logTail)
	if err != nil {
		return nil, err
	}
	var found []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		// Every line begins with the time of the engine and a space.
		if at := bytes.IndexByte(line, '{'); at >= 0 {
			line = line[at:]
		}
		var entry struct {
			Level      string `json:"level"`
			Logger     string `json:"logger"`
			Message    string `json:"msg"`
			Error      string `json:"error"`
			Identifier string `json:"identifier"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Level != "error" || !strings.HasPrefix(entry.Logger, "tls") {
			continue
		}
		if entry.Identifier != host && !strings.Contains(entry.Error, host) {
			continue
		}
		text := entry.Message
		if entry.Error != "" {
			text += ": " + entry.Error
		}
		found = append(found, shortened([]byte(text)))
	}
	if len(found) > limit {
		found = found[len(found)-limit:]
	}
	return slices.Clip(found), nil
}
