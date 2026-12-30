package secret

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// pattern returns bytes that follow no text: every byte value occurs,
// NUL included.
func pattern(length int) []byte {
	content := make([]byte, length)
	state := uint32(2463534242)
	var word [4]byte
	for i := range content {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		binary.LittleEndian.PutUint32(word[:], state)
		content[i] = word[1]
	}
	return content
}

// Spec: SCT-003, CFG-038
func TestResolve_File_Paths(t *testing.T) {
	const content = "content-of-the-secret-file"
	tests := []struct {
		name string
		// prepare writes the file and returns the path of the definition.
		prepare func(t *testing.T, p *project) string
	}{
		{
			name: "relative_path_against_the_folder_of_the_configuration",
			prepare: func(_ *testing.T, p *project) string {
				p.write("keys/signing.pem", []byte(content), 0o600)
				return "./keys/signing.pem"
			},
		},
		{
			name: "relative_path_that_is_not_normalised",
			prepare: func(_ *testing.T, p *project) string {
				p.write("keys/signing.pem", []byte(content), 0o600)
				p.write("other/placeholder", []byte("x"), 0o600)
				return "other/../keys//signing.pem"
			},
		},
		{
			name: "absolute_path_outside_the_project",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				return writeFile(t, filepath.Join(p.home, "outside", "key"), []byte(content), 0o600)
			},
		},
		{
			name: "home_directory",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				writeFile(t, filepath.Join(p.home, ".keys", "key"), []byte(content), 0o600)
				return "~/.keys/key"
			},
		},
		{
			name: "tilde_alone_is_no_home_directory",
			prepare: func(_ *testing.T, p *project) string {
				p.write("~other/key", []byte(content), 0o600)
				return "~other/key"
			},
		},
		{
			name: "no_expansion_of_variables_and_patterns",
			prepare: func(_ *testing.T, p *project) string {
				p.write("$HOME/*.pem", []byte(content), 0o600)
				p.write("$HOME/other.pem", []byte("another file"), 0o600)
				return "$HOME/*.pem"
			},
		},
		{
			name: "symbolic_link_inside_the_project",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				p.write("keys/real.pem", []byte(content), 0o600)
				if err := os.Symlink("real.pem", filepath.Join(p.root, "keys", "link.pem")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return "keys/link.pem"
			},
		},
		{
			name: "symbolic_link_in_an_absolute_path",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				writeFile(t, filepath.Join(p.home, "real", "key"), []byte(content), 0o600)
				link := filepath.Join(p.home, "link")
				if err := os.Symlink(filepath.Join(p.home, "real", "key"), link); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return link
			},
		},
		{
			name: "owner_may_read_only",
			prepare: func(_ *testing.T, p *project) string {
				p.write("key", []byte(content), 0o400)
				return "key"
			},
		},
		{
			name: "owner_may_do_everything",
			prepare: func(_ *testing.T, p *project) string {
				p.write("key", []byte(content), 0o700)
				return "key"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			path := tt.prepare(t, p)
			// The current directory of the test is not the project root.
			r := p.resolver(Definition{Name: "signing_key", Kind: SourceFile, Source: path})
			wantValue(t, r, "signing_key", []byte(content))
		})
	}
}

// Spec: SCT-003, SCT-014
func TestResolve_File_Failures(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(t *testing.T, p *project) string
		code     exit.Code
		mentions []string
		// notAsRoot is true for a case that the superuser does not meet,
		// because no permission bit keeps it from reading.
		notAsRoot bool
	}{
		{
			name:     "does_not_exist",
			prepare:  func(*testing.T, *project) string { return "keys/missing.pem" },
			code:     exit.SecretSourceMissing,
			mentions: []string{"the file keys/missing.pem", "does not exist"},
		},
		{
			name: "absolute_path_does_not_exist",
			prepare: func(_ *testing.T, p *project) string {
				return filepath.Join(p.home, "missing")
			},
			code:     exit.SecretSourceMissing,
			mentions: []string{"does not exist"},
		},
		{
			name: "cannot_be_read",
			prepare: func(_ *testing.T, p *project) string {
				p.write("key", []byte("unreadable-content-of-a-file"), 0o200)
				return "key"
			},
			code:      exit.SecretSourceMissing,
			mentions:  []string{"the file key", "cannot be read", "permission denied"},
			notAsRoot: true,
		},
		{
			name: "folder_cannot_be_entered",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				p.write("locked/key", []byte("unreachable-content-of-a-file"), 0o600)
				folder := filepath.Join(p.root, "locked")
				if err := os.Chmod(folder, 0); err != nil {
					t.Fatalf("lock the folder: got error %v, want none", err)
				}
				t.Cleanup(func() { _ = os.Chmod(folder, 0o700) }) //nolint:gosec // a directory of the test, which is removed at its end
				return "locked/key"
			},
			code:      exit.SecretSourceMissing,
			mentions:  []string{"cannot be read"},
			notAsRoot: true,
		},
		{
			name: "home_directory_not_known",
			prepare: func(_ *testing.T, p *project) string {
				p.home = ""
				return "~/key"
			},
			code:     exit.SecretSourceMissing,
			mentions: []string{"the file ~/key", "home directory"},
		},
		{
			name: "directory",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				if err := os.Mkdir(filepath.Join(p.root, "keys"), 0o700); err != nil {
					t.Fatalf("create the folder: got error %v, want none", err)
				}
				return "keys"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file keys", "a directory"},
		},
		{
			name: "named_pipe",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				if err := syscall.Mkfifo(filepath.Join(p.root, "pipe"), 0o600); err != nil {
					t.Fatalf("create the named pipe: got error %v, want none", err)
				}
				return "pipe"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file pipe", "a named pipe"},
		},
		{
			name: "named_pipe_through_a_link",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				if err := syscall.Mkfifo(filepath.Join(p.root, "pipe"), 0o600); err != nil {
					t.Fatalf("create the named pipe: got error %v, want none", err)
				}
				if err := os.Symlink("pipe", filepath.Join(p.root, "link")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return "link"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file link", "a named pipe"},
		},
		{
			name:     "device",
			prepare:  func(*testing.T, *project) string { return os.DevNull },
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file " + os.DevNull, "a device"},
		},
		{
			name: "link_to_a_directory",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				if err := os.Symlink(".", filepath.Join(p.root, "self")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return "self"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"a directory"},
		},
		{
			name:     "leaves_the_project_root",
			prepare:  func(*testing.T, *project) string { return "../home/outside" },
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file ../home/outside", "outside the project root"},
		},
		{
			name: "leaves_the_project_root_through_a_link_to_a_file",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				target := writeFile(t, filepath.Join(p.home, "outside"), []byte("content-outside-the-project"), 0o600)
				if err := os.Symlink(target, filepath.Join(p.root, "link")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return "link"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file link", "outside the project root"},
		},
		{
			name: "leaves_the_project_root_through_a_link_to_a_folder",
			prepare: func(t *testing.T, p *project) string {
				t.Helper()
				writeFile(t, filepath.Join(p.home, "certs", "site.pem"), []byte("content-outside-the-project"), 0o600)
				if err := os.Symlink("../home/certs", filepath.Join(p.root, "certs")); err != nil {
					t.Fatalf("create the link: got error %v, want none", err)
				}
				return "certs/site.pem"
			},
			code:     exit.SecretSourceInvalid,
			mentions: []string{"the file certs/site.pem", "outside the project root"},
		},
		{
			name: "larger_than_the_limit",
			prepare: func(_ *testing.T, p *project) string {
				p.write("large", bytes.Repeat([]byte("x"), maxContent+1), 0o600)
				return "large"
			},
			code:     exit.SecretTooLarge,
			mentions: []string{"the file large", "1 MiB"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.notAsRoot && os.Geteuid() == 0 {
				t.Skip("the superuser reads a file whatever its permission bits are")
			}
			p := newProject(t)
			path := tt.prepare(t, p)
			r := p.resolver(Definition{Name: "signing_key", Kind: SourceFile, Source: path})
			started := time.Now()
			wantFailure(t, r, "signing_key", tt.code, tt.mentions...)
			if took := time.Since(started); took > 5*time.Second {
				t.Errorf("time of the failed read: got %s, want a read that does not wait", took)
			}
		})
	}
}

// SCT-003-1 and SCT-014-2: a file that the group or others can reach is
// refused, the error states the mode and the command that corrects it,
// and it holds nothing of the content.
//
// Spec: SCT-003, SCT-014
func TestResolve_File_Permissions(t *testing.T) {
	tests := []struct {
		name string
		mode os.FileMode
		// shown is the mode as the error states it, and empty for a
		// mode that is accepted.
		shown string
	}{
		{name: "others_may_read", mode: 0o644, shown: "0644"},
		{name: "group_may_read", mode: 0o640, shown: "0640"},
		{name: "others_may_read_only", mode: 0o604, shown: "0604"},
		{name: "group_may_write", mode: 0o620, shown: "0620"},
		{name: "others_may_execute", mode: 0o601, shown: "0601"},
		{name: "everyone_may_do_everything", mode: 0o777, shown: "0777"},
		{name: "group_only", mode: 0o040, shown: "0040"},
		{name: "owner_only", mode: 0o600},
	}
	const content = "abc123xyz789"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			path := p.write("keys/signing.pem", []byte(content), tt.mode)
			r := p.resolver(Definition{Name: "signing_key", Kind: SourceFile, Source: "./keys/signing.pem"})
			if tt.shown == "" {
				wantValue(t, r, "signing_key", []byte(content))
				return
			}
			failure := failureOf(t, r, "signing_key", exit.SecretFilePermissions,
				"the file ./keys/signing.pem", "mode "+tt.shown, "chmod 600 -- "+shellWord(path))
			if strings.Contains(renderings(failure), content) {
				t.Errorf("error %s: got the content of the file in it, want none", failure.Code)
			}
		})
	}
}

// The mode that counts is that of the file that a link leads to.
//
// Spec: SCT-003
func TestResolve_File_PermissionsThroughALink(t *testing.T) {
	p := newProject(t)
	p.write("real", []byte("content-behind-a-link"), 0o644)
	if err := os.Symlink("real", filepath.Join(p.root, "link")); err != nil {
		t.Fatalf("create the link: got error %v, want none", err)
	}
	r := p.resolver(Definition{Name: "signing_key", Kind: SourceFile, Source: "link"})
	wantFailure(t, r, "signing_key", exit.SecretFilePermissions, "the file link", "mode 0644")
}

// The command that corrects the mode names the file as one word.
//
// Spec: SCT-003
func TestResolve_File_PermissionsOfAPathWithSpaces(t *testing.T) {
	p := newProject(t)
	path := p.write("my keys/it's.pem", []byte("content-of-a-file-with-spaces"), 0o644)
	r := p.resolver(Definition{Name: "signing_key", Kind: SourceFile, Source: "my keys/it's.pem"})
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	wantFailure(t, r, "signing_key", exit.SecretFilePermissions, "chmod 600 -- "+quoted)
}

// SCT-003-2: a binary file is the value byte for byte, also with NUL
// bytes and at the limit of the size.
//
// Spec: SCT-003, SCT-006
func TestResolve_File_Binary(t *testing.T) {
	tests := []struct {
		name    string
		content []byte
	}{
		{name: "with_nul_bytes", content: append(pattern(2729), 0, 0)},
		{name: "64_kib", content: pattern(64 << 10)},
		{name: "ends_with_a_line_feed", content: []byte("binary\x00content\n")},
		{name: "one_byte", content: []byte{0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.write("certs/client.p12", tt.content, 0o600)
			r := p.resolver(Definition{Name: "client_bundle", Kind: SourceFile, Source: "./certs/client.p12", Format: FormatBinary})
			wantValue(t, r, "client_bundle", tt.content)
		})
	}
}

// A file of exactly 1 MiB is taken as the content.
//
// Spec: SCT-003
func TestReadFile_AtTheLimit(t *testing.T) {
	p := newProject(t)
	want := pattern(maxContent)
	p.write("large", want, 0o600)
	definition := Definition{Name: "large", Kind: SourceFile, Source: "large", Format: FormatBinary}
	content, failed := p.resolver(definition).readFile(definition)
	if failed != nil {
		t.Fatalf("a file of exactly 1 MiB: got the fault %s, want its content", failed.code)
	}
	if !bytes.Equal(content, want) {
		t.Errorf("content: got %d bytes that differ from the %d bytes of the file", len(content), len(want))
	}
}

// Two file sources are one read when they resolve to the same path.
//
// Spec: SCT-008
func TestResolver_FilesWithTheSamePath(t *testing.T) {
	p := newProject(t)
	absolute := filepath.Join(p.home, "key")
	r := p.resolver(
		Definition{Name: "a", Kind: SourceFile, Source: "keys/data.json", Format: FormatJSON, Field: "/a"},
		Definition{Name: "b", Kind: SourceFile, Source: "./other/../keys//data.json", Format: FormatJSON, Field: "/b"},
		Definition{Name: "c", Kind: SourceFile, Source: "keys/other.json"},
		Definition{Name: "d", Kind: SourceFile, Source: "~/key"},
		Definition{Name: "e", Kind: SourceFile, Source: absolute},
		Definition{Name: "f", Kind: SourceFile, Source: "key"},
	)
	origin := func(name string) *reading { return r.secrets[r.positions[name]].origin }
	tests := []struct {
		name         string
		first, other string
		want         bool
	}{
		{name: "same_relative_path", first: "a", other: "b", want: true},
		{name: "other_relative_path", first: "a", other: "c"},
		{name: "home_and_absolute_path", first: "d", other: "e", want: true},
		{name: "relative_and_absolute_path", first: "f", other: "e"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := origin(tt.first) == origin(tt.other); got != tt.want {
				t.Errorf("one read for %s and %s: got %t, want %t", tt.first, tt.other, got, tt.want)
			}
		})
	}
}

func TestShellWord(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "plain_path", text: "/srv/app/keys/signing-1.pem", want: "/srv/app/keys/signing-1.pem"},
		{name: "space", text: "/srv/my app/key", want: "'/srv/my app/key'"},
		{name: "quote", text: "it's", want: `'it'\''s'`},
		{name: "expansion", text: "$(id)", want: "'$(id)'"},
		{name: "empty", text: "", want: "''"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shellWord(tt.text); got != tt.want {
				t.Errorf("shellWord(%q): got %s, want %s", tt.text, got, tt.want)
			}
		})
	}
}
