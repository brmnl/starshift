package state

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"
)

// mustNamespace returns the namespace of the project "shop" and the
// environment "production".
func mustNamespace(t *testing.T) Namespace {
	t.Helper()
	n, err := NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return n
}

// Spec: STA-001
func TestLayout(t *testing.T) {
	n := mustNamespace(t)
	file := func(path string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("got %v, want no error", err)
		}
		return path
	}
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "state_directory", got: Dir, want: "/var/lib/starshift"},
		{name: "version", got: VersionFile, want: "VERSION"},
		{name: "server_freeze", got: ServerLock().FreezeFile, want: "freeze"},
		{name: "server_holder", got: ServerLock().HolderFile, want: "server.holder"},
		{name: "server_evict", got: ServerLock().EvictFile, want: "server.evict"},
		{name: "audit", got: AuditFile, want: "audit.jsonl"},
		{name: "audit_earlier", got: EarlierAuditFile, want: "audit.jsonl.1"},
		{name: "server_lock", got: ServerLock().File, want: "locks/server.lock"},
		{name: "server_step_lock", got: ServerLock().StepFile, want: "locks/server.step.lock"},
		{name: "audit_lock", got: AuditLockFile, want: "locks/audit.lock"},
		{name: "lock", got: n.Lock().File, want: "locks/shop/production/lock"},
		{name: "step_lock", got: n.Lock().StepFile, want: "locks/shop/production/step.lock"},
		{name: "live", got: LiveFile, want: "ingress/live.caddy"},
		{name: "activation", got: ActivationFile, want: "ingress/activation.json"},
		{name: "generation", got: Generation(42).Dir(), want: "ingress/gen/42"},
		{name: "main_file", got: Generation(42).MainFile(), want: "ingress/gen/42/Caddyfile"},
		{name: "settings", got: Generation(42).SettingsFile(), want: "ingress/gen/42/settings.json"},
		{name: "site_file", got: Generation(42).SiteFile(n), want: "ingress/gen/42/sites/shop-production.caddy"},
		{name: "site_record", got: Generation(42).SiteRecordFile(n), want: "ingress/gen/42/sites/shop-production.json"},
		{name: "namespace", got: n.Dir(), want: "projects/shop/production"},
		{name: "holder", got: n.Lock().HolderFile, want: "projects/shop/production/holder"},
		{name: "evict", got: n.Lock().EvictFile, want: "projects/shop/production/evict"},
		{name: "freeze", got: n.Lock().FreezeFile, want: "projects/shop/production/freeze"},
		{
			name: "release_record",
			got:  file(n.ReleaseFile(7, "20261229-143015-3f9a1c2b")),
			want: "projects/shop/production/releases/7-20261229-143015-3f9a1c2b.json",
		},
		{name: "service_record", got: file(n.ServiceFile("worker")), want: "projects/shop/production/services/worker.json"},
		{name: "stateful_record", got: file(n.StatefulFile("db")), want: "projects/shop/production/stateful/db.json"},
		{name: "update_gate", got: file(n.UpdateGateFile("db")), want: "projects/shop/production/stateful/db.hooks.json"},
		{
			name: "release_gate",
			got:  file(n.ReleaseGateFile("20261229-143015-3f9a1c2b")),
			want: "projects/shop/production/hooks/20261229-143015-3f9a1c2b.json",
		},
		{name: "logs", got: n.LogsDir(), want: "projects/shop/production/logs"},
		{
			name: "log_tail",
			got: file(n.LogFile(time.Date(2026, time.December, 29, 15, 30, 15, 900, time.FixedZone("CET", 3600)), "worker",
				"3f9a1c2b5d6e7f8091a2b3c4d5e6f7083f9a1c2b5d6e7f8091a2b3c4d5e6f708")),
			want: "projects/shop/production/logs/20261229T143015Z-worker-3f9a1c2b5d6e.log",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %q, want %q", tt.got, tt.want)
			}
		})
	}

	t.Run("directories", func(t *testing.T) {
		want := []string{
			"projects/shop/production",
			"projects/shop/production/releases",
			"projects/shop/production/services",
			"projects/shop/production/stateful",
			"projects/shop/production/hooks",
			"projects/shop/production/logs",
		}
		if got := n.Dirs(); !slices.Equal(got, want) {
			t.Errorf("Dirs: got %q, want %q", got, want)
		}
	})
}

// Spec: STA-001
func TestParseLogFile(t *testing.T) {
	n := mustNamespace(t)
	at := time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC)
	const container = "3f9a1c2b5d6e7f8091a2b3c4d5e6f7083f9a1c2b5d6e7f8091a2b3c4d5e6f708"
	for _, service := range []string{"worker", "a", "job-runner-2"} {
		t.Run("name_of_"+service, func(t *testing.T) {
			file, err := n.LogFile(at, service, container)
			if err != nil {
				t.Fatalf("LogFile: got %v, want no error", err)
			}
			name := strings.TrimPrefix(file, n.LogsDir()+"/")
			gotAt, gotService, gotContainer, ok := ParseLogFile(name)
			if !ok || !gotAt.Equal(at) || gotService != service || gotContainer != container[:12] {
				t.Errorf("ParseLogFile(%q): got %s, %q, %q and %t, want %s, %q and %q", name, gotAt, gotService, gotContainer, ok, at, service, container[:12])
			}
		})
	}
	refused := map[string]string{
		"empty":                       "",
		"no_suffix":                   "20261229T143015Z-worker-3f9a1c2b5d6e",
		"other_suffix":                "20261229T143015Z-worker-3f9a1c2b5d6e.json",
		"no_time":                     "worker-3f9a1c2b5d6e.log",
		"time_without_its_form":       "2026-12-29T14:30:15Z-worker-3f9a1c2b5d6e.log",
		"time_that_does_not_exist":    "20261340T143015Z-worker-3f9a1c2b5d6e.log",
		"no_service":                  "20261229T143015Z-3f9a1c2b5d6e.log",
		"service_that_is_not_valid":   "20261229T143015Z-Worker-3f9a1c2b5d6e.log",
		"short_identifier":            "20261229T143015Z-worker-3f9a.log",
		"long_identifier":             "20261229T143015Z-worker-3f9a1c2b5d6e7f.log",
		"identifier_in_upper_case":    "20261229T143015Z-worker-3F9A1C2B5D6E.log",
		"temporary_file":              ".20261229T143015Z-worker-3f9a1c2b5d6e.log.tmp",
		"path_in_another_directory":   "../20261229T143015Z-worker-3f9a1c2b5d6e.log",
		"only_time_and_a_hyphen":      "20261229T143015Z-.log",
		"separator_that_is_no_hyphen": "20261229T143015Z_worker-3f9a1c2b5d6e.log",
	}
	for name, value := range refused {
		t.Run(name, func(t *testing.T) {
			if _, service, container, ok := ParseLogFile(value); ok {
				t.Errorf("ParseLogFile(%q): got the service %q and the container %q, want the name refused", value, service, container)
			}
		})
	}
}

// hostileNames are values that must never become a component of a path.
func hostileNames() map[string]string {
	return map[string]string{
		"empty":             "",
		"parent":            "..",
		"current":           ".",
		"separator":         "a/b",
		"traversal":         "../../etc",
		"absolute":          "/etc",
		"dot":               "a.b",
		"leading_hyphen":    "-rf",
		"trailing_hyphen":   "shop-",
		"leading_digit":     "1shop",
		"upper_case":        "Shop",
		"space":             "a b",
		"line_feed":         "shop\nproduction",
		"nul":               "shop\x00",
		"quote":             "shop'",
		"substitution":      "$(touch marker)",
		"semicolon":         "a;b",
		"underscore":        "a_b",
		"not_ascii":         "café",
		"thirty_three":      strings.Repeat("a", 33),
		"control_character": "a\x1bb",
	}
}

// Spec: SEC-017
func TestNewNamespace(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		for _, name := range []string{"a", "shop", "shop-2", "a1", strings.Repeat("a", 32)} {
			n, err := NewNamespace(name, name)
			if err != nil {
				t.Errorf("NewNamespace(%q, %q): got %v, want no error", name, name, err)
			}
			if n.Project() != name || n.Environment() != name {
				t.Errorf("NewNamespace(%q, %q): got %q and %q, want the names", name, name, n.Project(), n.Environment())
			}
		}
	})
	for name, value := range hostileNames() {
		t.Run(name, func(t *testing.T) {
			var refused *NameError
			if _, err := NewNamespace(value, "production"); !errors.As(err, &refused) || refused.Value != value {
				t.Errorf("NewNamespace(%q, production): got %v, want a NameError with the value", value, err)
			}
			if _, err := NewNamespace("shop", value); !errors.As(err, &refused) || refused.Value != value {
				t.Errorf("NewNamespace(shop, %q): got %v, want a NameError with the value", value, err)
			}
		})
	}
}

// Spec: SEC-017
func TestNamespace_RefusesInvalidNames(t *testing.T) {
	n := mustNamespace(t)
	release := "20261229-143015-3f9a1c2b"
	for name, value := range hostileNames() {
		t.Run(name, func(t *testing.T) {
			paths := map[string]func() (string, error){
				"ServiceFile":     func() (string, error) { return n.ServiceFile(value) },
				"StatefulFile":    func() (string, error) { return n.StatefulFile(value) },
				"UpdateGateFile":  func() (string, error) { return n.UpdateGateFile(value) },
				"ReleaseGateFile": func() (string, error) { return n.ReleaseGateFile(value) },
				"ReleaseFile":     func() (string, error) { return n.ReleaseFile(1, value) },
				"LogFile":         func() (string, error) { return n.LogFile(time.Time{}, value, "3f9a1c2b5d6e") },
			}
			for function, build := range paths {
				var refused *NameError
				if got, err := build(); !errors.As(err, &refused) || got != "" {
					t.Errorf("%s(%q): got %q and %v, want no path and a NameError", function, value, got, err)
				}
			}
		})
	}
	t.Run("container_identifier", func(t *testing.T) {
		for _, value := range []string{"", "3f9a1c2b5d6", "3F9A1C2B5D6E", "3f9a1c2b5d6g", "../../../etc", "3f9a1c2b5d6e/x"} {
			var refused *NameError
			if got, err := n.LogFile(time.Time{}, "worker", value); !errors.As(err, &refused) || got != "" {
				t.Errorf("LogFile(worker, %q): got %q and %v, want no path and a NameError", value, got, err)
			}
		}
	})
	t.Run("sequence_number_zero", func(t *testing.T) {
		if got, err := n.ReleaseFile(0, release); err == nil {
			t.Errorf("ReleaseFile(0): got %q, want an error", got)
		}
	})
	t.Run("message_quotes_the_value", func(t *testing.T) {
		_, err := n.ServiceFile("a\x1b[31mb")
		if err == nil || strings.ContainsRune(err.Error(), '\x1b') {
			t.Errorf("ServiceFile: got %v, want an error without the control character", err)
		}
	})
}

// Spec: REL-001
func TestValidRelease(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "valid", value: "20261229-143015-3f9a1c2b", want: true},
		{name: "empty", value: "", want: false},
		{name: "upper_case", value: "20261229-143015-3F9A1C2B", want: false},
		{name: "short_hash", value: "20261229-143015-3f9a1c2", want: false},
		{name: "long_hash", value: "20261229-143015-3f9a1c2b0", want: false},
		{name: "no_hyphens", value: "20261229x143015x3f9a1c2b", want: false},
		{name: "letters_in_date", value: "2026122a-143015-3f9a1c2b", want: false},
		{name: "letters_in_time", value: "20261229-14301a-3f9a1c2b", want: false},
		{name: "separator", value: "20261229-143015-3f9a/c2b", want: false},
		{name: "line_feed", value: "20261229-143015-3f9a1c2\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidRelease(tt.value); got != tt.want {
				t.Errorf("ValidRelease(%q): got %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}

// Spec: STA-007
func TestValidOperation(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "valid", value: "3f9a1c2b5d6e7f8091a2b3c4d5e6f708", want: true},
		{name: "empty", value: "", want: false},
		{name: "short", value: "3f9a1c2b5d6e7f8091a2b3c4d5e6f70", want: false},
		{name: "long", value: "3f9a1c2b5d6e7f8091a2b3c4d5e6f7080", want: false},
		{name: "upper_case", value: "3F9A1C2B5D6E7F8091A2B3C4D5E6F708", want: false},
		{name: "not_hexadecimal", value: "3f9a1c2b5d6e7f8091a2b3c4d5e6f70g", want: false},
		{name: "line_feed", value: "3f9a1c2b5d6e7f8091a2b3c4d5e6f70\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidOperation(tt.value); got != tt.want {
				t.Errorf("ValidOperation(%q): got %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}

// Spec: STA-001
func TestParseReleaseFile(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		seq     uint64
		release string
		ok      bool
	}{
		{name: "valid", file: "7-20261229-143015-3f9a1c2b.json", seq: 7, release: "20261229-143015-3f9a1c2b", ok: true},
		{name: "large", file: "18446744073709551615-20261229-143015-3f9a1c2b.json", seq: 18446744073709551615, release: "20261229-143015-3f9a1c2b", ok: true},
		{name: "overflow", file: "18446744073709551616-20261229-143015-3f9a1c2b.json"},
		{name: "zero", file: "0-20261229-143015-3f9a1c2b.json"},
		{name: "leading_zero", file: "07-20261229-143015-3f9a1c2b.json"},
		{name: "no_number", file: "-20261229-143015-3f9a1c2b.json"},
		{name: "sign", file: "+7-20261229-143015-3f9a1c2b.json"},
		{name: "no_suffix", file: "7-20261229-143015-3f9a1c2b"},
		{name: "temporary_file", file: ".7-20261229-143015-3f9a1c2b.json.tmp"},
		{name: "directory", file: "releases/7-20261229-143015-3f9a1c2b.json"},
		{name: "release_not_valid", file: "7-20261229-143015-3f9a1c2.json"},
		{name: "empty", file: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seq, release, ok := ParseReleaseFile(tt.file)
			if seq != tt.seq || release != tt.release || ok != tt.ok {
				t.Errorf("ParseReleaseFile(%q): got %d, %q, %t, want %d, %q, %t", tt.file, seq, release, ok, tt.seq, tt.release, tt.ok)
			}
		})
	}
}

// Spec: STA-003, SEC-025
func TestModes(t *testing.T) {
	tests := []struct {
		name string
		mode fs.FileMode
		want string
	}{
		{name: "file", mode: FileMode, want: "-rw-rw----"},
		{name: "directory", mode: DirMode, want: "dgrwxrwx---"},
		{name: "ingress_file", mode: IngressFileMode, want: "-rw-rw-r--"},
		{name: "ingress_directory", mode: IngressDirMode, want: "dgrwxrwxr-x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.mode.String(); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
			if tt.mode&fs.ModeSticky != 0 {
				t.Errorf("got the sticky bit in %s, want none", tt.mode)
			}
			if !tt.mode.IsDir() && tt.mode.Perm()&0o111 != 0 {
				t.Errorf("got an execute permission bit in %s, want none", tt.mode)
			}
		})
	}
}
