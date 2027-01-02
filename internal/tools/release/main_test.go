package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// The tests of this file build small programs with the Go command and keep
// a repository of git in a temporary folder. Neither needs the network: the
// programs have no dependency.

// toolsOrSkip skips a test when the Go command or git is missing.
func toolsOrSkip(t *testing.T) {
	t.Helper()
	for _, name := range []string{"go", "git"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
}

// fakeRepository writes a repository with the layout of starshift whose
// program prints a version line, commits it and tags the commit v<version>.
func fakeRepository(t *testing.T, version string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module github.com/brmnl/starshift\n\ngo 1.24\n",
		// A small program keeps the compression of the archives short
		// under the race detector.
		// It writes a completion script for "completion <shell>".
		"cmd/starshift/main.go":         "package main\n\nimport (\n\t\"os\"\n\t\"syscall\"\n)\n\nfunc main() {\n\tif len(os.Args) == 3 && os.Args[1] == \"completion\" {\n\t\t_, _ = syscall.Write(1, []byte(\"complete \"+os.Args[2]+\"\\n\"))\n\t\treturn\n\t}\n\t_, _ = syscall.Write(1, []byte(\"Version: test\\n\"))\n}\n",
		"LICENSE":                       "Apache License\nVersion 2.0, January 2004\n",
		"NOTICE":                        "StarShift\nCopyright 2026 The StarShift authors\n",
		acceptedFile:                    "# No module.\n",
		schemaDir + "/a-v1.schema.json": "{}\n",
		schemaDir + "/b-v1.schema.json": "{\"b\": 1}\n",
		installScript:                   "#!/bin/sh\nmain() {\n\t:\n}\n\nmain \"$@\"\n",
	}
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatalf("create the folder of %s: got error %v, want none", name, err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch", "main"},
		{"add", "--all"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message", "release"},
		{"-c", "tag.gpgSign=false", "tag", "v" + version},
	} {
		if _, err := git(t.Context(), root, args...); err != nil {
			t.Fatalf("git %s: got error %v, want none", args[0], err)
		}
	}
	return root
}

// The files of a release of the same tag are the same bytes in every run,
// and they pass the check; a changed byte, a missing file and a further
// file fail it.
//
// Spec: DST-001, DST-002, DST-003, DST-007, DST-045
func TestDist(t *testing.T) {
	toolsOrSkip(t)
	const version = "0.3.1-rc.1"
	repo := fakeRepository(t, version)
	first, second := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "second")
	nfpm := fakeNFPMPath(t)
	for _, dir := range []string{first, second} {
		if err := runDist(t.Context(), io.Discard, repo, version, dir, nfpm); err != nil {
			t.Fatalf("runDist: got error %v, want none", err)
		}
	}
	for _, sub := range []string{assetsDir, binariesDir, upgradeDir} {
		got, want := treeSums(t, filepath.Join(second, sub)), treeSums(t, filepath.Join(first, sub))
		if !slices.Equal(got, want) {
			t.Errorf("%s of the second run: got\n%s\nwant the files of the first run\n%s", sub, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	var out bytes.Buffer
	if err := runCheck(t.Context(), &out, repo, version, first); err != nil {
		t.Fatalf("runCheck: got error %v and output\n%s\nwant none", err, out.String())
	}
	for _, p := range platforms() {
		if !strings.Contains(out.String(), p.String()+": ") {
			t.Errorf("summary of the check: got\n%s\nwant a line for %s", out.String(), p)
		}
	}
	for _, p := range packagePlatforms() {
		for _, f := range packageFormats() {
			if !strings.Contains(out.String(), f.fileName(version, p)+": ") {
				t.Errorf("summary of the check: got\n%s\nwant a line for %s", out.String(), f.fileName(version, p))
			}
			if _, err := os.Stat(filepath.Join(first, upgradeDir, f.fileName(upgradeVersion, p))); err != nil {
				t.Errorf("the package of %s from which the test upgrades: got error %v, want none", upgradeVersion, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(first, stagingDir)); err == nil {
		t.Errorf("the folder %s: got it after dist, want none", stagingDir)
	}

	assets := filepath.Join(first, assetsDir)
	schemas := []string{"a-v1.schema.json", "b-v1.schema.json"}
	archive := platforms()[0].archiveName(version)
	deb := formatDeb.fileName(version, packagePlatforms()[0])
	tests := []struct {
		name   string
		change func(fstest.MapFS)
		want   []string
	}{
		{name: "unchanged", change: func(fstest.MapFS) {}},
		{
			name: "changed_byte",
			change: func(tree fstest.MapFS) {
				content := slices.Clone(tree[archive].Data)
				content[len(content)/2] ^= 1
				tree[archive] = &fstest.MapFile{Data: content}
			},
			// The damaged archive either fails to decompress or holds a
			// damaged file; the checksum fails in both cases.
			want: []string{"checksums.txt, line 14: " + archive + " has another checksum (DST-003)"},
		},
		{
			name: "changed_package",
			change: func(tree fstest.MapFS) {
				content := slices.Clone(tree[deb].Data)
				content[len(content)/2] ^= 1
				tree[deb] = &fstest.MapFile{Data: content}
			},
			want: []string{"checksums.txt, line 8: " + deb + " has another checksum (DST-003)"},
		},
		{
			name:   "missing_package",
			change: func(tree fstest.MapFS) { delete(tree, deb) },
			want: []string{
				"checksums.txt, line 8: " + deb + " cannot be read: open " + deb + ": file does not exist",
				"the file " + deb + " is missing (DST-002)",
			},
		},
		{
			name:   "missing_file",
			change: func(tree fstest.MapFS) { delete(tree, "b-v1.schema.json") },
			want: []string{
				"checksums.txt, line 2: b-v1.schema.json cannot be read: open b-v1.schema.json: file does not exist",
				"the file b-v1.schema.json is missing (DST-002)",
			},
		},
		{
			name:   "further_file",
			change: func(tree fstest.MapFS) { tree["extra.txt"] = &fstest.MapFile{Data: []byte("extra\n")} },
			want:   []string{"checksums.txt has no line for extra.txt (DST-003)", "extra.txt is no file of a release (DST-002)"},
		},
		{
			name:   "signature_bundle",
			change: func(tree fstest.MapFS) { tree[bundleFile] = &fstest.MapFile{Data: []byte("{}")} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := fstest.MapFS{}
			entries, err := os.ReadDir(assets)
			if err != nil {
				t.Fatalf("read the assets: got error %v, want none", err)
			}
			for _, entry := range entries {
				content, err := os.ReadFile(filepath.Join(assets, entry.Name())) //nolint:gosec // A file of the test.
				if err != nil {
					t.Fatalf("read %s: got error %v, want none", entry.Name(), err)
				}
				tree[entry.Name()] = &fstest.MapFile{Data: content}
			}
			tt.change(tree)
			problems, _, err := checkAssets(t.Context(), tree, version, schemas)
			if err != nil {
				t.Fatalf("checkAssets: got error %v, want none", err)
			}
			got := slices.DeleteFunc(problems, func(p string) bool {
				// A damaged archive or package may add problems of its
				// content.
				for _, f := range packageFormats() {
					if strings.HasPrefix(p, f.fileName(version, platforms()[0])+": ") {
						return true
					}
				}
				return strings.HasPrefix(p, archive+": ")
			})
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("checkAssets: got %q, want %q", got, tt.want)
			}
		})
	}
}

// treeSums returns a line with the checksum and the name of every file
// below a folder.
func treeSums(t *testing.T, dir string) []string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // A file of the test.
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		name, _ := filepath.Rel(dir, path)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+name)
		return nil
	})
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", dir, err)
	}
	return lines
}

// A release is built only from the clean commit of its tag, so that the
// binaries record the version, the commit and the time of the tag.
//
// Spec: DST-007, DST-009
func TestDist_RefusesAnotherSource(t *testing.T) {
	toolsOrSkip(t)
	tests := []struct {
		name    string
		prepare func(t *testing.T, repo string)
		version string
		want    string
	}{
		{name: "no_such_tag", prepare: func(*testing.T, string) {}, version: "0.4.0", want: "the tag v0.4.0 does not exist"},
		{
			name: "changed_file",
			prepare: func(t *testing.T, repo string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(repo, "NOTICE"), []byte("changed\n"), 0o600); err != nil {
					t.Fatalf("write: got error %v, want none", err)
				}
			},
			version: "0.3.0", want: "the working tree differs from the commit of the tag",
		},
		{
			name: "further_file",
			prepare: func(t *testing.T, repo string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(repo, "further.txt"), nil, 0o600); err != nil {
					t.Fatalf("write: got error %v, want none", err)
				}
			},
			version: "0.3.0", want: "the working tree differs from the commit of the tag",
		},
		{
			name: "tag_of_another_commit",
			prepare: func(t *testing.T, repo string) {
				t.Helper()
				if _, err := git(t.Context(), repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
					"commit", "--quiet", "--allow-empty", "--message", "later"); err != nil {
					t.Fatalf("git commit: got error %v, want none", err)
				}
			},
			version: "0.3.0", want: "the tag v0.3.0 names the commit",
		},
		{name: "no_version", prepare: func(*testing.T, string) {}, version: "v0.3.0", want: "is no version of a release"},
		{name: "upgrade_version", prepare: func(*testing.T, string) {}, version: upgradeVersion, want: "is the version from which the package tests upgrade"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := fakeRepository(t, "0.3.0")
			tt.prepare(t, repo)
			out := filepath.Join(t.TempDir(), "out")
			err := runDist(t.Context(), io.Discard, repo, tt.version, out, fakeNFPMPath(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("runDist: got error %v, want one that contains %q", err, tt.want)
			}
			if _, statErr := os.Stat(out); statErr == nil {
				t.Errorf("runDist: got the folder %s, want none after a refusal", out)
			}
		})
	}
}

// The build information of a binary of the tag is accepted, and every
// difference from it is named.
//
// Spec: DST-007
func TestCheckBuildInfo(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	good := func() *debug.BuildInfo {
		return &debug.BuildInfo{
			GoVersion: "go1.27.5", Path: mainModule + "/cmd/starshift",
			Main: debug.Module{Path: mainModule, Version: "v1.2.3"},
			Deps: []*debug.Module{{Path: "example.test/a", Version: "v1.0.0", Sum: "h1:x"}},
			Settings: []debug.BuildSetting{
				{Key: "-trimpath", Value: "true"},
				{Key: "CGO_ENABLED", Value: "0"},
				{Key: "GOOS", Value: "linux"},
				{Key: "GOARCH", Value: "arm64"},
				{Key: "vcs", Value: "git"},
				{Key: "vcs.revision", Value: revision},
				{Key: "vcs.modified", Value: "false"},
			},
		}
	}
	tests := []struct {
		name   string
		change func(*debug.BuildInfo)
		want   []string
	}{
		{name: "build_of_the_tag", change: func(*debug.BuildInfo) {}},
		{
			name:   "pseudo_version",
			change: func(i *debug.BuildInfo) { i.Main.Version = "v0.0.0-20270101000000-0123456789ab+dirty" },
			want:   []string{`the version is "v0.0.0-20270101000000-0123456789ab+dirty", not v1.2.3`},
		},
		{
			name:   "modified_tree_and_cgo",
			change: func(i *debug.BuildInfo) { i.Settings[1].Value = "1"; i.Settings[6].Value = "true" },
			want:   []string{`the build setting CGO_ENABLED is "1", not "0"`, `the build setting vcs.modified is "true", not "false"`},
		},
		{
			name:   "no_trimpath",
			change: func(i *debug.BuildInfo) { i.Settings = i.Settings[1:] },
			want:   []string{`the build setting -trimpath is "", not "true"`},
		},
		{
			name:   "replaced_module",
			change: func(i *debug.BuildInfo) { i.Deps[0].Replace = &debug.Module{Path: "../a", Version: ""} },
			want:   []string{"the module example.test/a is replaced by ../a "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := good()
			tt.change(info)
			if got := checkBuildInfo(info, platform{"linux", "arm64"}, "1.2.3", revision); !slices.Equal(got, tt.want) {
				t.Errorf("checkBuildInfo: got %q, want %q", got, tt.want)
			}
		})
	}
}

// An archive depends only on its files and the time; it holds them in the
// given order with the owner 0.
//
// Spec: DST-007
func TestMakeArchive(t *testing.T) {
	at := time.Date(2027, 1, 4, 9, 15, 30, 123, time.FixedZone("x", 3600))
	files := []archiveFile{{name: "starshift", mode: 0o755, content: []byte("binary")}, {name: "LICENSE", mode: 0o644, content: []byte("licence")}}
	first, err := makeArchive(at, files)
	if err != nil {
		t.Fatalf("makeArchive: got error %v, want none", err)
	}
	second, err := makeArchive(at.UTC(), files)
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("makeArchive a second time: got other bytes or error %v, want the same bytes", err)
	}
	later, err := makeArchive(at.Add(time.Second), files)
	if err != nil || bytes.Equal(first, later) {
		t.Errorf("makeArchive at another time: got the same bytes or error %v, want other bytes", err)
	}
	entries, err := readArchive(first)
	if err != nil {
		t.Fatalf("readArchive: got error %v, want none", err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.header.Name+" "+string(e.content)+" "+e.header.ModTime.UTC().Format(time.RFC3339)+" "+e.header.Uname)
		if e.header.Uid != 0 || e.header.Gid != 0 {
			t.Errorf("%s: got the owner %d and group %d, want 0", e.header.Name, e.header.Uid, e.header.Gid)
		}
	}
	want := []string{"starshift binary 2027-01-04T08:15:30Z ", "LICENSE licence 2027-01-04T08:15:30Z "}
	if !slices.Equal(got, want) {
		t.Errorf("entries: got %q, want %q", got, want)
	}
}

// The check names every library of a binary that DST-001 does not allow.
//
// Spec: DST-001
func TestLinkedLibraries(t *testing.T) {
	toolsOrSkip(t)
	binary := func(p platform, args ...string) []byte {
		t.Helper()
		content, err := os.ReadFile(smallProgram(t, p, args...))
		if err != nil {
			t.Fatalf("read the binary: got error %v, want none", err)
		}
		return content
	}
	linux, darwin := platform{"linux", "amd64"}, platform{"darwin", "arm64"}
	tests := []struct {
		name   string
		p      platform
		binary []byte
		want   []string
	}{
		{name: "static_linux", p: linux, binary: binary(linux)},
		{name: "darwin", p: darwin, binary: binary(darwin)},
		{
			name: "position_independent_linux", p: linux, binary: binary(linux, "-buildmode=pie"),
			want: []string{
				"the binary has the program header PT_INTERP, so it is not statically linked (DST-001)",
				"the binary has the program header PT_DYNAMIC, so it is not statically linked (DST-001)",
			},
		},
		{name: "other_architecture", p: platform{"linux", "arm64"}, binary: binary(linux), want: []string{"the binary is for EM_X86_64, not EM_AARCH64"}},
		{name: "darwin_as_linux", p: linux, binary: binary(darwin), want: []string{"the binary is no ELF file: "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, got := linkedLibraries(tt.p, tt.binary)
			// A message that names an error of the standard library is
			// compared up to that error.
			if !slices.EqualFunc(got, tt.want, strings.HasPrefix) {
				t.Errorf("linkedLibraries: got %q, want %q", got, tt.want)
			}
		})
	}
}

// The bill of materials names the archive, the program, the toolchain and
// every module with its licence, and depends only on its input.
//
// Spec: DST-005
func TestSBOM(t *testing.T) {
	in := sbomInput{
		artefact: "starshift_1.2.3_linux_amd64.tar.gz", digest: strings.Repeat("ab", 32), version: "1.2.3",
		revision: "0123456789abcdef0123456789abcdef01234567", created: time.Date(2027, 1, 4, 9, 15, 0, 0, time.UTC),
		info: &debug.BuildInfo{
			GoVersion: "go1.27.5", Main: debug.Module{Path: mainModule, Version: "v1.2.3"},
			Deps: []*debug.Module{{Path: "example.test/a", Version: "v1.0.0", Sum: "h1:a"}, {Path: "example.test/b", Version: "v0.2.0", Sum: "h1:b"}},
		},
		accepted: map[string]string{"example.test/a": "MIT", "example.test/b": "BSD-3-Clause"},
	}
	first, err := sbom(in)
	if err != nil {
		t.Fatalf("sbom: got error %v, want none", err)
	}
	second, err := sbom(in)
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("sbom a second time: got other bytes or error %v, want the same bytes", err)
	}
	modules, toolchain, err := sbomModules(first)
	if err != nil {
		t.Fatalf("sbomModules: got error %v, want none", err)
	}
	if want := []string{"example.test/a v1.0.0", "example.test/b v0.2.0"}; !slices.Equal(modules, want) || toolchain != "go1.27.5" {
		t.Errorf("sbomModules: got %q and %q, want %q and go1.27.5", modules, toolchain, want)
	}
	for _, want := range []string{`"spdxVersion": "SPDX-2.3"`, `"created": "2027-01-04T09:15:00Z"`, `"licenseDeclared": "BSD-3-Clause"`, `"checksumValue": "` + in.digest + `"`} {
		if !bytes.Contains(first, []byte(want)) {
			t.Errorf("document: got no %s, want it", want)
		}
	}
	delete(in.accepted, "example.test/b")
	if _, err := sbom(in); err == nil {
		t.Errorf("sbom with a module that is not accepted: got no error, want one")
	}
}

// The notices name every module with its licence and hold its texts.
//
// Spec: DST-033
func TestNoticesFile(t *testing.T) {
	info := &debug.BuildInfo{GoVersion: "go1.27.5", Deps: []*debug.Module{{Path: "example.test/b", Version: "v0.2.0"}, {Path: "example.test/a", Version: "v1.0.0"}}}
	accepted := map[string]string{"example.test/a": "MIT", "example.test/b": "Apache-2.0"}
	texts := map[string][]namedText{
		toolchainKey:                          {{name: "LICENSE", content: []byte("Go licence\n")}},
		moduleKey("example.test/a", "v1.0.0"): {{name: "LICENSE", content: []byte("MIT text")}},
		moduleKey("example.test/b", "v0.2.0"): {{name: "LICENSE", content: []byte("Apache text")}, {name: "NOTICE", content: []byte("B notice")}},
	}
	got, err := noticesFile([]byte("StarShift\n"), info, accepted, texts)
	if err != nil {
		t.Fatalf("noticesFile: got error %v, want none", err)
	}
	text := string(got)
	for _, want := range []string{
		"StarShift\n\n", "- Go standard library and runtime go1.27.5 (BSD-3-Clause)\n- Module: example.test/a v1.0.0 (MIT)\n- Module: example.test/b v0.2.0 (Apache-2.0)\n",
		"\nModule: example.test/a v1.0.0\nLicence: MIT\n\n--- LICENSE ---\n\nMIT text\n", "--- NOTICE ---\n\nB notice\n", "Go licence\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notices: got\n%s\nwant it to contain %q", text, want)
		}
	}
	delete(texts, moduleKey("example.test/a", "v1.0.0"))
	if _, err := noticesFile(nil, info, accepted, texts); err == nil {
		t.Errorf("noticesFile without the texts of a module: got no error, want one")
	}
}

// The median of the starts decides: a single slow start among fast ones
// does not fail the pipeline (case DST-001-2).
//
// Spec: DST-001
func TestMedian(t *testing.T) {
	ms := time.Millisecond
	slowOnce := slices.Repeat([]time.Duration{30 * ms}, 19)
	slowOnce = append(slowOnce, 80*ms)
	tests := []struct {
		name  string
		times []time.Duration
		want  time.Duration
	}{
		{name: "one_slow_start", times: slowOnce, want: 30 * ms},
		{name: "odd", times: []time.Duration{3 * ms, 1 * ms, 2 * ms}, want: 2 * ms},
		{name: "even", times: []time.Duration{4 * ms, 1 * ms, 2 * ms, 60 * ms}, want: 3 * ms},
		{name: "slow_half", times: append(slices.Repeat([]time.Duration{30 * ms}, 9), slices.Repeat([]time.Duration{80 * ms}, 11)...), want: 80 * ms},
		{name: "none", times: nil, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := median(tt.times); got != tt.want {
				t.Errorf("median: got %s, want %s", got, tt.want)
			}
		})
	}
}

// smallProgram builds a program that prints a version line for a platform
// and returns the path of the binary.
func smallProgram(t *testing.T, p platform, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/small\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatalf("write: got error %v, want none", err)
	}
	program := "package main\n\nimport \"syscall\"\n\nfunc main() { _, _ = syscall.Write(1, []byte(\"Version: test\\n\")) }\n"
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(program), 0o600); err != nil {
		t.Fatalf("write: got error %v, want none", err)
	}
	out := filepath.Join(t.TempDir(), "small")
	ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", append(append([]string{"build", "-trimpath"}, args...), "-o", out, ".")...) //nolint:gosec // The arguments are constants of the tests.
	cmd.Dir = dir
	cmd.Env = append(goEnvironment(), "GOOS="+p.goos, "GOARCH="+p.goarch, "CGO_ENABLED=0", "GOFLAGS=")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build for %s: got error %v, want none: %s", p, err, output)
	}
	return out
}

// The start time is measured on the binary itself, and a median above the
// limit fails.
//
// Spec: DST-001
func TestRunStartTime(t *testing.T) {
	toolsOrSkip(t)
	native := smallProgram(t, platform{runtime.GOOS, runtime.GOARCH})
	var out bytes.Buffer
	if err := runStartTime(t.Context(), &out, native, 3, time.Minute); err != nil {
		t.Fatalf("runStartTime: got error %v, want none", err)
	}
	if !strings.Contains(out.String(), "3 starts of") || !strings.Contains(out.String(), "median:") {
		t.Errorf("output: got %q, want the starts and the median", out.String())
	}
	if err := runStartTime(t.Context(), io.Discard, native, 3, time.Nanosecond); err == nil {
		t.Errorf("runStartTime with a limit of 1ns: got no error, want one")
	}
}

// The release notes are the section of the version in the changelog, the
// values of the verification, and the state of verification of every
// platform of Tier 1 with the address of the compatibility matrix of the
// release; a version without a section has none.
//
// Spec: DST-040, DST-019, DST-020
func TestReleaseNotes(t *testing.T) {
	changelog := "# Changelog\n\n## Unreleased\n\n- Later.\n\n## [1.2.3] - 2027-01-04\n\n### Fixed\n\n- A fix.\n\n## [1.2.2] - 2026-12-01\n\n- Earlier.\n\n## [1.2.4]\n"
	got, err := releaseNotes(changelog, "1.2.3")
	if err != nil {
		t.Fatalf("releaseNotes: got error %v, want none", err)
	}
	for _, want := range []string{
		"### Fixed\n\n- A fix.\n\n## Verification",
		"--certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v1.2.3 ",
		"--signer-workflow brmnl/starshift/.github/workflows/release.yml --source-ref refs/tags/v1.2.3\n",
		"```\n\n## Platforms\n\n",
		"The compatibility matrix of this release is https://github.com/brmnl/starshift/blob/v1.2.3/docs/compatibility.md.\n\n" + platformTable(tier1()),
		"| Server | Debian 13 | arm64 | not verified | ",
		"| Operator machine | macOS, runner `macos-latest` | arm64 | verified on a host | ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("notes: got\n%s\nwant it to contain %q", got, want)
		}
	}
	for _, unwanted := range []string{"Later", "Earlier", "2027-01-04"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("notes: got\n%s\nwant no %q", got, unwanted)
		}
	}
	for _, version := range []string{"1.2.4", "1.2.5", "1.2"} {
		if _, err := releaseNotes(changelog, version); err == nil {
			t.Errorf("releaseNotes of %s: got no error, want one", version)
		}
	}
}

// The version of a rehearsal is no version of a release: notes, which only
// a release runs, refuses it even where the changelog has its section, and
// accepts a version next to it.
//
// Spec: DST-009
func TestRunNotes_RefusesTheVersionOfARehearsal(t *testing.T) {
	repo := t.TempDir()
	changelog := "# Changelog\n\n## [0.0.1]\n\n- A change.\n\n## [0.0.0]\n\n- A change.\n"
	if err := os.WriteFile(filepath.Join(repo, changelogFile), []byte(changelog), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runNotes(io.Discard, repo, rehearsalVersion)
	if err == nil || !strings.Contains(err.Error(), "is the version of a rehearsal of the release pipeline, which no release uses") {
		t.Errorf("runNotes of %s: got error %v, want the refusal of the version of a rehearsal", rehearsalVersion, err)
	}
	if err := runNotes(io.Discard, repo, "0.0.1"); err != nil {
		t.Errorf("runNotes of 0.0.1: got error %v, want none", err)
	}
}

func TestParseAccepted(t *testing.T) {
	got, err := parseAccepted("# comment\n\nexample.test/a  MIT  direct  docs/decisions/x.md\nexample.test/b  ISC  indirect  example.test/a\n")
	if err != nil || len(got) != 2 || got["example.test/a"] != "MIT" || got["example.test/b"] != "ISC" {
		t.Errorf("parseAccepted: got %v and error %v, want the two licences", got, err)
	}
	if _, err := parseAccepted("example.test/a MIT\n"); err == nil {
		t.Errorf("parseAccepted of a short line: got no error, want one")
	}
}

// The install script of a release is the file of the repository; another
// content is a problem, and a missing file is one of checkAssets.
//
// Spec: DST-002, DST-045
func TestCheckInstallScript(t *testing.T) {
	t.Parallel()
	repo, assets := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, installScript), []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatalf("write: got error %v, want none", err)
	}
	if got := checkInstallScript(repo, assets); len(got) != 0 {
		t.Errorf("missing file: got %q, want no problem", got)
	}
	for _, tt := range []struct {
		content string
		want    []string
	}{
		{content: "#!/bin/sh\n"},
		{content: "#!/bin/sh\nexit 1\n", want: []string{"install.sh differs from the file of the repository (DST-045)"}},
	} {
		if err := os.WriteFile(filepath.Join(assets, installScript), []byte(tt.content), 0o600); err != nil {
			t.Fatalf("write: got error %v, want none", err)
		}
		if got := checkInstallScript(repo, assets); !slices.Equal(got, tt.want) {
			t.Errorf("content %q: got %q, want %q", tt.content, got, tt.want)
		}
	}
}
