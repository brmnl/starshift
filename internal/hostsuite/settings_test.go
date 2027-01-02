package hostsuite

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The variables of the suite.
const (
	// envDisposable holds the value disposable when the server of the
	// suite may be destroyed.
	envDisposable = "STARSHIFT_HOST_SUITE_DISPOSABLE"
	disposable    = "yes"
	// envAddress and envPort are the address and the port of the SSH
	// service of the server. The ports 80 and 443 of the ingress are
	// reached at the same address.
	envAddress = "STARSHIFT_HOST_SUITE_ADDRESS"
	envPort    = "STARSHIFT_HOST_SUITE_PORT"
	// envDir is the folder that .github/host-suite/build.sh filled, with
	// the public host key of the server added as host_key.pub.
	envDir = "STARSHIFT_HOST_SUITE_DIR"
)

// settings is where the server of the suite is and what was built for it.
type settings struct {
	address string
	port    int
	dir     string
}

// readSettings reads the variables of the suite. It refuses first when the
// server is not stated to be disposable, whatever the others hold.
func readSettings(getenv func(string) string) (settings, error) {
	if value := getenv(envDisposable); value != disposable {
		return settings{}, fmt.Errorf("%s is %q, not %q: the host suite installs and removes packages, restarts services and changes mounts on its server, and it runs only against a machine that may be destroyed",
			envDisposable, value, disposable)
	}
	address, err := netip.ParseAddr(getenv(envAddress))
	if err != nil {
		return settings{}, fmt.Errorf("%s: %w", envAddress, err)
	}
	port, err := strconv.ParseUint(getenv(envPort), 10, 16)
	if err != nil {
		return settings{}, fmt.Errorf("%s: %w", envPort, err)
	}
	if port == 0 {
		return settings{}, errors.New(envPort + " is 0, which is no port of a service")
	}
	dir := getenv(envDir)
	if !filepath.IsAbs(dir) {
		return settings{}, fmt.Errorf("%s is %q, which is no absolute path", envDir, dir)
	}
	return settings{address: address.String(), port: int(port), dir: dir}, nil
}

// The suite refuses to start unless the variable says that the server is
// disposable, in exactly the one word.
//
// Spec: DST-019
func TestReadSettings(t *testing.T) {
	complete := map[string]string{envDisposable: "yes", envAddress: "127.0.0.1", envPort: "22", envDir: "/tmp/suite"}
	tests := []struct {
		name string
		// change replaces variables of the complete set; an empty value
		// stands for a variable that is not set.
		change map[string]string
		want   settings
		// wantErr is the variable that the error names first.
		wantErr string
	}{
		{name: "complete", want: settings{address: "127.0.0.1", port: 22, dir: "/tmp/suite"}},
		{name: "ipv6", change: map[string]string{envAddress: "::1", envPort: "2222"}, want: settings{address: "::1", port: 2222, dir: "/tmp/suite"}},
		{name: "not_disposable", change: map[string]string{envDisposable: ""}, wantErr: envDisposable},
		{name: "another_word", change: map[string]string{envDisposable: "true"}, wantErr: envDisposable},
		{name: "another_case", change: map[string]string{envDisposable: "YES"}, wantErr: envDisposable},
		{name: "nothing_set", change: map[string]string{envDisposable: "", envAddress: "", envPort: "", envDir: ""}, wantErr: envDisposable},
		{name: "no_address", change: map[string]string{envAddress: ""}, wantErr: envAddress},
		{name: "host_name", change: map[string]string{envAddress: "localhost"}, wantErr: envAddress},
		{name: "no_port", change: map[string]string{envPort: ""}, wantErr: envPort},
		{name: "port_zero", change: map[string]string{envPort: "0"}, wantErr: envPort},
		{name: "port_too_high", change: map[string]string{envPort: "65536"}, wantErr: envPort},
		{name: "no_folder", change: map[string]string{envDir: ""}, wantErr: envDir},
		{name: "relative_folder", change: map[string]string{envDir: "suite"}, wantErr: envDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readSettings(func(name string) string {
				if value, changed := tt.change[name]; changed {
					return value
				}
				return complete[name]
			})
			if tt.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Errorf("readSettings: got error %v, want one that begins with %s", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("readSettings: got %+v and error %v, want %+v", got, err, tt.want)
			}
		})
	}
}
