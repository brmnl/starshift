package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// resolveWith returns the effective configuration of a text whose variable
// VALUE holds the given value. The project root is the folder root, or no
// folder for an empty text.
func resolveWith(tb testing.TB, text, value, root string) (*Effective, error) {
	tb.Helper()
	cfg, err := decode(Source{Name: testFile, Root: root}, []byte(text), "1.4.0")
	if err != nil {
		tb.Fatalf("decode: got error %v, want a configuration\n%s", err, text)
	}
	effective, err := cfg.Resolve(DefaultEnvironment, func(string) (string, bool) { return value, true })
	if err != nil {
		if invalid := new(InvalidError); !errors.As(err, &invalid) || effective != nil {
			tb.Fatalf("Resolve with %q: got configuration %t and error %v, want only an *InvalidError", value, effective != nil, err)
		}
	}
	return effective, err
}

// wordOf returns the text of the scalar below a path of keys.
func wordOf(t *testing.T, document *Node, keys ...string) string {
	t.Helper()
	node := document
	for _, key := range keys {
		entry, found := node.Entry(key)
		if !found {
			t.Fatalf("effective configuration: got no key %s of %q, want it", key, keys)
		}
		node = entry.Value
	}
	return node.Text
}

// dockerReference returns the grammar of an image reference as Docker
// states it: the name with an optional registry address, the tag and the
// digest. It is written from that grammar and not from the parser of this
// package, which accepts a part of it.
func dockerReference() *regexp.Regexp {
	const (
		label     = `(?:[a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9-]*[a-zA-Z0-9])`
		domain    = `(?:` + label + `(?:\.` + label + `)*|\[[a-fA-F0-9:.]+\])(?::[0-9]+)?`
		component = `[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*`
		name      = `(?:` + domain + `/)?` + component + `(?:/` + component + `)*`
		tag       = `[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}`
		digest    = `sha256:[0-9a-f]{64}|sha384:[0-9a-f]{96}|sha512:[0-9a-f]{128}`
	)
	return regexp.MustCompile(`\A(` + name + `)(?::(` + tag + `))?(?:@(` + digest + `))?\z`)
}

// FuzzImageReference checks the parser of image references: it never
// fails, a reference that it accepts is one in the syntax of Docker, its
// parts are those that Docker reads, and the effective configuration
// holds an accepted reference byte for byte. A reference that the parser
// refuses makes the configuration invalid.
//
// Spec: SEC-032
func FuzzImageReference(f *testing.F) {
	digest := "@sha256:" + strings.Repeat("0a", 32)
	for _, seed := range []string{
		"", "app", "shop/app:1.4", "registry.example.com:5000/a/b_c/d-e:v1" + digest, "app" + digest, "localhost/app", "[2001:db8::1]:5000/app",
		"Registry.example.com/app:Tag", "app@sha256:" + strings.Repeat("0", 32), "app@md5:" + strings.Repeat("0", 32), "app@sha512:" + strings.Repeat("f", 128),
		"app:", "app:a b", "App:1", "a:b:c", "a//b", "-app", "a_-b", "a___b", "a.b_c/app", "registry.example.com:0/app", "https://x/app", "app:1\n", "app:1;id", "$(id)", "\x00", "\xff",
		strings.Repeat("a", 256), "app:" + strings.Repeat("a", 129),
	} {
		f.Add(seed)
	}
	grammar := dockerReference()
	const text = minimal + "  db:\n    image: ${VALUE}\n"
	f.Fuzz(func(t *testing.T, reference string) {
		parts, accepted := parseImage(reference)
		effective, err := resolveWith(t, text, reference, "")
		// The reference of an external image names a tag or a digest.
		if wantValid := accepted && (parts.tag || parts.digest); (err == nil) != wantValid {
			t.Fatalf("configuration with the image %q: got error %v, want a valid configuration: %t", reference, err, wantValid)
		}
		if !accepted {
			return
		}
		if effective != nil {
			if got := wordOf(t, effective.Document, keyServices, "db", "image"); got != reference {
				t.Fatalf("image of the effective configuration: got %q, want the reference as written, %q", got, reference)
			}
		}
		match := grammar.FindStringSubmatch(reference)
		if match == nil {
			t.Fatalf("parseImage(%q): got the reference accepted, want it refused: it is none in the syntax of Docker", reference)
		}
		name, tag, digest := match[1], match[2], match[3]
		if parts.tag != (tag != "") || parts.digest != (digest != "") {
			t.Fatalf("parseImage(%q): got %+v, want the tag %q and the digest %q", reference, parts, tag, digest)
		}
		again := name
		if tag != "" {
			again += ":" + tag
		}
		if digest != "" {
			again += "@" + digest
		}
		if again != reference {
			t.Fatalf("parts of %q: got %q when they are joined, want the reference", reference, again)
		}
		if registry := registryOf(reference); registry != "" && !strings.HasPrefix(name, registry+"/") {
			t.Fatalf("registryOf(%q): got %q, want the start of the name %q", reference, registry, name)
		}
	})
}

// linkedProject creates a project root that holds files, folders and
// symbolic links that stay inside it, and links that lead out of it in
// each way. It returns the root, free of links itself.
func linkedProject(tb testing.TB) string {
	tb.Helper()
	parent, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatalf("resolve the temporary folder: got error %v, want none", err)
	}
	root := filepath.Join(parent, "project")
	for _, folder := range []string{"project/conf/deep", "project-other"} {
		if err := os.MkdirAll(filepath.Join(parent, filepath.FromSlash(folder)), 0o700); err != nil {
			tb.Fatalf("create the folder %s: got error %v, want none", folder, err)
		}
	}
	for _, file := range []string{"outside", "project-other/file", "project/file", "project/conf/file", "project/conf/deep/file"} {
		if err := os.WriteFile(filepath.Join(parent, filepath.FromSlash(file)), nil, 0o600); err != nil {
			tb.Fatalf("write the file %s: got error %v, want none", file, err)
		}
	}
	for link, target := range map[string]string{
		"in": "conf", "conf/up": "..", "conf/near": "deep/file", "chain": "in/deep", "absent": "conf/none", "loop": "loop",
		"out": "..", "conf/out": "../..", "sibling": "../project-other", "file-out": "../outside", "gone": "../none",
		"chain-out": "conf/out", "absolute": "/etc", "absolute-in": filepath.Join(root, "conf"),
	} {
		if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(link))); err != nil {
			tb.Fatalf("create the link %s: got error %v, want none", link, err)
		}
	}
	return root
}

// destination follows an absolute path link by link and returns the path
// without links that it leads to, whether that path exists or not, and
// whether the links end.
func destination(path string) (string, bool) {
	reached := string(filepath.Separator)
	rest := strings.Split(path, string(filepath.Separator))
	for followed := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			reached = filepath.Dir(reached)
			continue
		}
		next := filepath.Join(reached, part)
		target, err := os.Readlink(next)
		if err != nil {
			reached = next
			continue
		}
		if followed++; followed > 40 {
			return "", false
		}
		if filepath.IsAbs(target) {
			reached = string(filepath.Separator)
		}
		rest = append(strings.Split(target, string(filepath.Separator)), rest...)
	}
	return reached, true
}

// below reports whether path is the folder root or lies inside it.
func below(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

// FuzzProjectPath checks the paths of the project: for no text that the
// configuration accepts as a path does the path lead out of the project
// root, by its components or through a symbolic link. Where a path leads
// is found here by following each link, and not by the code that the
// validation uses. The paths of a build are looked up in the source that
// is built, so the configuration decides on their form only.
//
// Spec: CFG-038, SEC-032
func FuzzProjectPath(f *testing.F) {
	for _, seed := range []string{
		"", ".", "..", "file", "none", "conf/file", "conf/../file", "conf/../../outside", "../project/file", "../project-other/file", "/etc/passwd", "~/file",
		"in/file", "conf/up/file", "chain/file", "absent", "loop", "loop/file", "out", "out/outside", "out/project/file", "conf/out/outside", "sibling/file", "file-out", "gone", "gone/x",
		"chain-out/outside", "absolute/passwd", "absolute-in/file", "out/../file", "in/../../outside", "conf//file", "conf/./file", "..\\outside", "a\nb", "a\x00b", "$(id)", "\xff", "...", "..a/b",
	} {
		f.Add(seed)
	}
	root := linkedProject(f)
	const (
		file   = minimal + "  app:\n    files: [{source: \"${VALUE}\", target: /etc/app.conf}]\n"
		secret = minimal + "secrets:\n  token:\n    file: ${VALUE}\n"
		folder = minimal + "build:\n  context: ${VALUE}\n"
		recipe = minimal + "build:\n  context: conf/deep\n  dockerfile: ${VALUE}\n"
	)
	for _, text := range []string{file, secret, folder, recipe} {
		if _, err := resolveWith(f, text, "file", root); err != nil {
			f.Fatalf("configuration with the path file: got error %v, want it accepted", err)
		}
	}
	f.Fuzz(func(t *testing.T, name string) {
		// A file that the project gives, and the file of a secret, which
		// may lie outside the project when its path is absolute or starts
		// with "~/".
		for what, text := range map[string]string{"files": file, "secrets": secret} {
			if _, err := resolveWith(t, text, name, root); err != nil {
				continue
			}
			if what == "secrets" && (strings.HasPrefix(name, "/") || strings.HasPrefix(name, "~/")) {
				continue
			}
			if name == "" || filepath.IsAbs(name) || strings.ContainsAny(name, "\x00\n\r") {
				t.Fatalf("%s: got the path %q accepted, want it refused for its form", what, name)
			}
			// The path is resolved in its shortest form (CFG-038).
			path := filepath.Join(root, name)
			if reached, ends := destination(path); !below(path, root) || (ends && !below(reached, root)) {
				t.Fatalf("%s: got the path %q accepted, which leads to %s, want no path outside %s", what, name, reached, root)
			}
		}
		for what, text := range map[string]string{"build.context": folder, "build.dockerfile": recipe} {
			if _, err := resolveWith(t, text, name, root); err != nil {
				continue
			}
			base := root
			if what == "build.dockerfile" {
				base = filepath.Join(root, "conf", "deep")
			}
			if path := filepath.Join(base, name); filepath.IsAbs(name) || !below(path, root) {
				t.Fatalf("%s: got the path %q accepted, which names %s, want no path outside %s", what, name, path, root)
			}
		}
	})
}

// FuzzBindMountSource checks the sources of bind mounts, in both forms of
// a volume entry, of a service and of a task: no accepted source is a
// protected path, lies inside one or contains one, and every accepted
// source is absolute and normalised. The protected paths are written here
// as the specification lists them.
//
// Spec: SEC-018, SEC-032
func FuzzBindMountSource(f *testing.F) {
	protected := []string{
		"/etc", "/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker", "/var/lib/starshift", "/root", "/home", "/boot",
	}
	for _, path := range protected {
		f.Add(path)
		f.Add(path + "/inside")
		f.Add(path + "-beside")
		f.Add("/srv/.." + path)
		f.Add("/" + path)
	}
	for _, seed := range []string{
		"", "/", "/var", "/var/", "/var/lib", "/srv", "/srv/data", "/var/lib/myapp", "/var/run/docker.sock", "/run/docker.sock", "/./etc", "/srv/data/", "/srv//data",
		"data", "../etc", "/srv:/target", "/etc:/target:ro", "/srv/\u00e9", "/ETC", "/srv\n/etc", "/srv\x00", "/\xff", "$(id)",
	} {
		f.Add(seed)
	}
	const service, task = minimal + "  app:\n    volumes: ", minimal + "tasks:\n  migrate:\n    service: web\n    command: [migrate]\n    volumes: "
	entries := []string{`["${VALUE}:/data"]`, `[{type: bind, source: "${VALUE}", target: /data}]`}
	for _, holder := range []string{service, task} {
		for _, entry := range entries {
			if _, err := resolveWith(f, holder+entry+"\n", "/srv/data", ""); err != nil {
				f.Fatalf("volumes %s with /srv/data: got error %v, want it accepted", entry, err)
			}
		}
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, holder := range []string{service, task} {
			for _, entry := range entries {
				if _, err := resolveWith(t, holder+entry+"\n", text, ""); err != nil {
					continue
				}
				source := text
				if strings.HasPrefix(entry, `["`) {
					source, _, _ = strings.Cut(text, ":")
					if !strings.HasPrefix(source, "/") {
						// The entry names a volume.
						continue
					}
				}
				if !strings.HasPrefix(source, "/") || filepath.Clean(source) != source || strings.ContainsAny(source, "\x00\n\r") {
					t.Fatalf("volumes %s with %q: got the source accepted, want it refused: it is no absolute, normalised path", entry, text)
				}
				if at := slices.IndexFunc(protected, func(path string) bool { return below(source, path) || below(path, source) || source == "/" }); at >= 0 {
					t.Fatalf("volumes %s with %q: got the source accepted, want it refused for the protected path %s", entry, text, protected[at])
				}
			}
		}
	})
}
