package pointer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCheckName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{name: "application", input: "shop-production", valid: true},
		{name: "one_letter", input: "a", valid: true},
		{name: "digits", input: "2024", valid: true},
		{name: "longest", input: strings.Repeat("a", 128), valid: true},
		{name: "empty", input: ""},
		{name: "too_long", input: strings.Repeat("a", 129)},
		{name: "dot", input: "."},
		{name: "parent", input: ".."},
		{name: "dot_at_the_start", input: ".web"},
		{name: "dot_inside", input: "web.new"},
		{name: "slash", input: "shop/web"},
		{name: "backslash", input: `shop\web`},
		{name: "absolute", input: "/etc"},
		{name: "upper_case", input: "Web"},
		{name: "underscore", input: "web_1"},
		{name: "space", input: "web 1"},
		{name: "hyphen_at_the_start", input: "-web"},
		{name: "hyphen_at_the_end", input: "web-"},
		{name: "zero_byte", input: "web\x00"},
		{name: "line_feed", input: "web\n"},
		{name: "not_ascii", input: "wéb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckName(tt.input); (err == nil) != tt.valid {
				t.Errorf("CheckName(%q): got error %v, want valid %t", tt.input, err, tt.valid)
			}
		})
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name                    string
		directory, app, service string
		valid                   bool
	}{
		{name: "valid", directory: "/etc/caddy/upstreams", app: "shop-production", service: "web", valid: true},
		{name: "relative_directory", directory: "upstreams", app: "shop-production", service: "web"},
		{name: "empty_directory", directory: "", app: "shop-production", service: "web"},
		{name: "directory_with_parent", directory: "/etc/caddy/../upstreams", app: "shop-production", service: "web"},
		{name: "directory_with_final_slash", directory: "/etc/caddy/upstreams/", app: "shop-production", service: "web"},
		{name: "application_with_separator", directory: "/etc/caddy/upstreams", app: "shop/production", service: "web"},
		{name: "application_parent", directory: "/etc/caddy/upstreams", app: "..", service: "web"},
		{name: "service_with_dot_at_the_start", directory: "/etc/caddy/upstreams", app: "shop-production", service: ".web"},
		{name: "service_empty", directory: "/etc/caddy/upstreams", app: "shop-production", service: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := New(tt.directory, tt.app, tt.service)
			if (err == nil) != tt.valid {
				t.Fatalf("New(): got error %v, want valid %t", err, tt.valid)
			}
			if !tt.valid {
				return
			}
			if got, want := file.Name(), tt.app+"/"+tt.service; got != want {
				t.Errorf("Name(): got %q, want %q", got, want)
			}
			if got := file.Directory(); got != tt.directory {
				t.Errorf("Directory(): got %q, want %q", got, tt.directory)
			}
		})
	}
}

// Spec: ING-049
func TestParse(t *testing.T) {
	longest := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "alias", content: "web-r2-k3x9\n", want: "web-r2-k3x9"},
		{name: "alias_with_dots", content: "web.internal\n", want: "web.internal"},
		{name: "address", content: "127.0.0.1\n", want: "127.0.0.1"},
		{name: "upper_case", content: "Web-R2\n", want: "Web-R2"},
		{name: "longest_alias", content: longest + "\n", want: longest},
		{name: "empty", content: ""},
		{name: "line_feed_alone", content: "\n"},
		{name: "cut_short", content: "web-r2-k3x9"},
		{name: "carriage_return", content: "web-r2-k3x9\r\n"},
		{name: "two_line_feeds", content: "web-r2-k3x9\n\n"},
		{name: "two_aliases", content: "web-r1\nweb-r2\n"},
		{name: "space_before", content: " web-r2\n"},
		{name: "space_after", content: "web-r2 \n"},
		{name: "port", content: "web-r2:8080\n"},
		{name: "path", content: "web-r2/x\n"},
		{name: "placeholder", content: "{env.HOME}\n"},
		{name: "address_of_version_6", content: "::1\n"},
		{name: "empty_label", content: "web..internal\n"},
		{name: "dot_at_the_end", content: "web.\n"},
		{name: "hyphen_at_the_start_of_a_label", content: "-web\n"},
		{name: "hyphen_at_the_end_of_a_label", content: "web-.internal\n"},
		{name: "label_too_long", content: strings.Repeat("a", 64) + "\n"},
		{name: "alias_too_long", content: longest + "d\n"},
		{name: "zero_byte", content: "web\x00\n"},
		{name: "not_ascii", content: "wéb\n"},
		{name: "larger_than_a_file", content: strings.Repeat("a.", 128) + "a\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.content))
			if tt.want == "" {
				if err == nil {
					t.Errorf("Parse(%q): got %q, want an error", tt.content, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Parse(%q): got %q and error %v, want %q", tt.content, got, err, tt.want)
			}
		})
	}
}

// A content that Parse accepts is an alias that CheckAlias accepts, followed
// by one line feed, and it fits into a pointer file.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"web-r2-k3x9\n", "web.internal\n", "127.0.0.1\n", "", "\n", "web", "web\r\n", "web\n\n", "a b\n", "-a\n", "a-\n",
		"web\x00\n", "{file./etc/passwd}\n", "../../etc/passwd\n", strings.Repeat("a", 300) + "\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		alias, err := Parse(content)
		if err != nil {
			if alias != "" {
				t.Errorf("Parse(%q): got alias %q with error %v, want no alias", content, alias, err)
			}
			return
		}
		if string(content) != alias+"\n" {
			t.Errorf("Parse(%q): got alias %q, want the content without its final line feed", content, alias)
		}
		if len(content) > MaxSize {
			t.Errorf("Parse(): accepted %d bytes, want at most %d", len(content), MaxSize)
		}
		if err := CheckAlias(alias); err != nil {
			t.Errorf("Parse(%q): got alias %q, which CheckAlias refuses: %v", content, alias, err)
		}
		if strings.ContainsAny(alias, "/\\:{}%$ \t\r\n\x00") {
			t.Errorf("Parse(%q): got alias %q, want letters, digits, hyphens and dots only", content, alias)
		}
	})
}

// layout is a directory of pointer files for a test of Read.
type layout struct {
	t         *testing.T
	directory string
}

func newLayout(t *testing.T) layout {
	t.Helper()
	return layout{t: t, directory: t.TempDir()}
}

// write creates the file with the content below the directory of the test.
func (l layout) write(name, content string) string {
	l.t.Helper()
	path := filepath.Join(l.directory, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		l.t.Fatal(err)
	}
	return path
}

// file returns the pointer file of the service "web" of the application
// "shop-production".
func (l layout) file() File {
	l.t.Helper()
	file, err := New(l.directory, "shop-production", "web")
	if err != nil {
		l.t.Fatal(err)
	}
	return file
}

// refused checks that the file is refused with the code, and that the
// description names the file by its two names only.
func (l layout) refused(code string) {
	l.t.Helper()
	alias, err := l.file().Read()
	var fault *Error
	if !errors.As(err, &fault) {
		l.t.Fatalf("Read(): got alias %q and error %v, want an *Error with the code %s", alias, err, code)
	}
	if fault.Code != code {
		l.t.Errorf("Read(): got the code %s (%s), want %s", fault.Code, fault.Detail, code)
	}
	if alias != "" {
		l.t.Errorf("Read(): got alias %q with an error, want none", alias)
	}
	if !strings.Contains(fault.Detail, "shop-production/web") || strings.Contains(fault.Detail, l.directory) {
		l.t.Errorf("Read(): got the description %q, want the two names of the file and not its directory", fault.Detail)
	}
}

// Spec: ING-019, ING-049
func TestFile_Read(t *testing.T) {
	t.Run("alias", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", "web-r2-k3x9\n")
		// The file of another application and a file beside it do not
		// matter.
		l.write("blog-production/web", "web-r7-aaaa\n")
		l.write("shop-production/web.new", "web-r3-bbbb\n")
		if got, err := l.file().Read(); err != nil || got != "web-r2-k3x9" {
			t.Errorf("Read(): got %q and error %v, want %q", got, err, "web-r2-k3x9")
		}
	})
	t.Run("replaced_by_rename", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", "web-r1-aaaa\n")
		if err := os.Rename(l.write("shop-production/web.new", "web-r2-bbbb\n"), filepath.Join(l.directory, "shop-production", "web")); err != nil {
			t.Fatal(err)
		}
		if got, err := l.file().Read(); err != nil || got != "web-r2-bbbb" {
			t.Errorf("Read(): got %q and error %v, want %q", got, err, "web-r2-bbbb")
		}
	})
	t.Run("directory_missing", func(t *testing.T) {
		l := newLayout(t)
		if err := os.Remove(l.directory); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeMissing)
	})
	t.Run("application_missing", func(t *testing.T) {
		l := newLayout(t)
		l.refused(CodeMissing)
	})
	t.Run("file_missing", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/api", "api-r1-aaaa\n")
		l.refused(CodeMissing)
	})
	t.Run("empty", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", "")
		l.refused(CodeMalformed)
	})
	t.Run("cut_short", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", "web-r2-k3x9")
		l.refused(CodeMalformed)
	})
	t.Run("two_lines", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", "web-r1-aaaa\nweb-r2-bbbb\n")
		l.refused(CodeMalformed)
	})
	t.Run("one_byte_too_large", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", strings.Repeat("a", MaxSize)+"\n")
		l.refused(CodeTooLarge)
	})
	t.Run("far_too_large", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web", strings.Repeat("a", 4<<20)+"\n")
		l.refused(CodeTooLarge)
	})
	t.Run("link_to_a_file_of_the_directory", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/other", "web-r2-k3x9\n")
		if err := os.Symlink("other", filepath.Join(l.directory, "shop-production", "web")); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeNotRegular)
	})
	t.Run("link_to_a_file_outside", func(t *testing.T) {
		l := newLayout(t)
		outside := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(outside, []byte("web-r2-k3x9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		l.write("shop-production/keep", "")
		if err := os.Symlink(outside, filepath.Join(l.directory, "shop-production", "web")); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeNotRegular)
	})
	t.Run("application_is_a_link", func(t *testing.T) {
		l := newLayout(t)
		l.write("blog-production/web", "web-r7-aaaa\n")
		if err := os.Symlink("blog-production", filepath.Join(l.directory, "shop-production")); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeNotRegular)
	})
	t.Run("application_is_a_link_to_the_outside", func(t *testing.T) {
		l := newLayout(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "web"), []byte("web-r2-k3x9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(l.directory, "shop-production")); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeNotRegular)
	})
	t.Run("application_is_a_file", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production", "web-r2-k3x9\n")
		l.refused(CodeNotRegular)
	})
	t.Run("file_is_a_directory", func(t *testing.T) {
		l := newLayout(t)
		l.write("shop-production/web/inside", "web-r2-k3x9\n")
		l.refused(CodeNotRegular)
	})
	t.Run("file_is_a_pipe", func(t *testing.T) {
		// A pipe without a writer would hold a reader for ever. It is
		// refused before it is opened.
		l := newLayout(t)
		l.write("shop-production/keep", "")
		if err := syscall.Mkfifo(filepath.Join(l.directory, "shop-production", "web"), 0o600); err != nil {
			t.Skipf("no pipe can be made here: %v", err)
		}
		l.refused(CodeNotRegular)
	})
	t.Run("file_may_not_be_read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the administrator reads every file")
		}
		l := newLayout(t)
		path := l.write("shop-production/web", "web-r2-k3x9\n")
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		l.refused(CodeUnreadable)
	})
}
