package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests of this package run release dist without nFPM: the test binary
// stands in for it when it is started under the name nfpm (TestMain). It
// reads the configuration that dist writes and writes a package in the
// format of nFPM with the writers of this file, which also make the
// packages of the tests of release check. The packages of the real nFPM are
// built and installed by the release workflow (job "packages").

// TestMain runs the stand-in for nFPM when the test binary is started as
// nfpm, and the tests otherwise.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "nfpm" {
		if err := fakeNFPM(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "nfpm:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeNFPMPath returns the path of a link named nfpm to the test binary.
func fakeNFPMPath(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("the test binary: got error %v, want none", err)
	}
	link := filepath.Join(t.TempDir(), "nfpm")
	if err := os.Symlink(self, link); err != nil {
		t.Fatalf("link the test binary: got error %v, want none", err)
	}
	return link
}

// fakeNFPM handles "package --config FILE --packager deb|rpm --target FILE"
// as nFPM does, for the configurations that dist writes.
func fakeNFPM(args []string) error {
	if len(args) != 7 || args[0] != "package" || args[1] != "--config" || args[3] != "--packager" || args[5] != "--target" {
		return fmt.Errorf("unexpected arguments %q", args)
	}
	content, err := os.ReadFile(args[2]) //nolint:gosec // The configuration that the test wrote.
	if err != nil {
		return err
	}
	var c nfpmConfig
	if err := json.Unmarshal(content, &c); err != nil {
		return err
	}
	pkg, err := testPackageFromConfig(c, packageFormat(args[4]))
	if err != nil {
		return err
	}
	return os.WriteFile(args[6], pkg.bytes(), 0o600) //nolint:gosec // The target that the test named.
}

// testPackage is a package that the writers of the tests write.
type testPackage struct {
	format                       packageFormat
	name, version, release, arch string
	depends, recommends          []string
	// scripts maps the name of a member of the control data of a Debian
	// package, or the tag of a script of an RPM package, to its content.
	scripts map[string]string
	files   []testFile
}

type testFile struct {
	path    string
	mode    int64
	dir     bool
	owner   string
	licence bool
	content []byte
}

// testPackageFromConfig returns the package that nFPM writes for a
// configuration, with the versions of nFPM 2.49.2: a Debian package has the
// version <core>~<pre-release>, an RPM package the version
// <core>~<pre-release with _ for -> and the release of the configuration,
// and a Debian package holds an entry for every folder above its files.
func testPackageFromConfig(c nfpmConfig, f packageFormat) (testPackage, error) {
	core, pre, _ := strings.Cut(c.Version, "-")
	p := testPackage{format: f, name: c.Name, depends: c.Depends, recommends: c.Recommends}
	switch f {
	case formatDeb:
		p.version, p.arch = core, c.Arch
		if pre != "" {
			p.version += "~" + pre
		}
	case formatRPM:
		p.version, p.release = core, c.Release
		if pre != "" {
			p.version += "~" + strings.ReplaceAll(pre, "-", "_")
		}
		p.arch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[c.Arch]
	default:
		return testPackage{}, fmt.Errorf("the packager %s", f)
	}
	dirs := map[string]bool{}
	for _, content := range c.Contents {
		if content.Type == "dir" {
			p.files = append(p.files, testFile{path: content.Destination, mode: int64(content.FileInfo.Mode), dir: true, owner: content.FileInfo.Owner})
			continue
		}
		data, err := os.ReadFile(content.Source)
		if err != nil {
			return testPackage{}, err
		}
		if f == formatDeb {
			for d := path.Dir(content.Destination); d != "/"; d = path.Dir(d) {
				dirs[d] = true
			}
		}
		p.files = append(p.files, testFile{
			path: content.Destination, mode: int64(content.FileInfo.Mode), owner: content.FileInfo.Owner,
			licence: content.Type == "license", content: data,
		})
	}
	for d := range dirs {
		p.files = append(p.files, testFile{path: d, mode: 0o755, dir: true, owner: "root"})
	}
	slices.SortFunc(p.files, func(a, b testFile) int { return strings.Compare(a.path, b.path) })
	return p, nil
}

// bytes returns the package in its format.
func (p testPackage) bytes() []byte {
	if p.format == formatRPM {
		return p.rpm()
	}
	return p.deb()
}

func (p testPackage) deb() []byte {
	control := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: %s\nDepends: %s\nRecommends: %s\nDescription: %s\n",
		p.name, p.version, p.arch, packageMaintainer, strings.Join(p.depends, ", "), strings.Join(p.recommends, ", "), packageSummary)
	controlFiles := []testFile{{path: "/control", mode: 0o644, owner: "root", content: []byte(control)}, {path: "/md5sums", mode: 0o644, owner: "root"}}
	for _, name := range sortedKeys(p.scripts) {
		controlFiles = append(controlFiles, testFile{path: "/" + name, mode: 0o755, owner: "root", content: []byte(p.scripts[name])})
	}
	var b bytes.Buffer
	b.WriteString("!<arch>\n")
	for _, m := range []arMember{
		{name: "debian-binary", content: []byte("2.0\n")},
		{name: "control.tar.gz", content: testTarGz(controlFiles)},
		{name: "data.tar.gz", content: testTarGz(p.files)},
	} {
		fmt.Fprintf(&b, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, 0, 0, 0, 0o644, len(m.content))
		b.Write(m.content)
		if len(m.content)%2 == 1 {
			b.WriteByte('\n')
		}
	}
	return b.Bytes()
}

func testTarGz(files []testFile) []byte {
	var b bytes.Buffer
	compressed := gzip.NewWriter(&b)
	archive := tar.NewWriter(compressed)
	for _, f := range files {
		h := &tar.Header{Name: "." + f.path, Mode: f.mode, Uname: f.owner, Gname: f.owner, Typeflag: tar.TypeReg, Size: int64(len(f.content))}
		if f.owner != "root" {
			h.Uid, h.Gid = 1000, 1000
		}
		if f.dir {
			h.Name, h.Typeflag, h.Size = h.Name+"/", tar.TypeDir, 0
		}
		if err := archive.WriteHeader(h); err != nil {
			panic(err)
		}
		if _, err := archive.Write(f.content); err != nil {
			panic(err)
		}
	}
	if err := archive.Close(); err != nil {
		panic(err)
	}
	if err := compressed.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// rpmHeaderWriter writes the index and the data of an RPM header.
type rpmHeaderWriter struct {
	index, store bytes.Buffer
	count        int
}

func (w *rpmHeaderWriter) add(tag, kind int, count int, data []byte) {
	for kind == 4 && w.store.Len()%4 != 0 {
		w.store.WriteByte(0)
	}
	for _, v := range []int{tag, kind, w.store.Len(), count} {
		_ = binary.Write(&w.index, binary.BigEndian, uint32(v)) //nolint:gosec // Small numbers of the test.
	}
	w.store.Write(data)
	w.count++
}

func (w *rpmHeaderWriter) strings(tag int, values ...string) {
	var data []byte
	for _, v := range values {
		data = append(append(data, v...), 0)
	}
	kind := 8
	if len(values) == 1 && tag < 1049 {
		kind = 6
	}
	w.add(tag, kind, len(values), data)
}

func (w *rpmHeaderWriter) ints(tag, kind int, values ...int64) {
	var data []byte
	for _, v := range values {
		if kind == 3 {
			data = binary.BigEndian.AppendUint16(data, uint16(v)) //nolint:gosec // Modes of the test.
		} else {
			data = binary.BigEndian.AppendUint32(data, uint32(v)) //nolint:gosec // Numbers of the test.
		}
	}
	w.add(tag, kind, len(values), data)
}

func (w *rpmHeaderWriter) bytes() []byte {
	var b bytes.Buffer
	b.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0})
	_ = binary.Write(&b, binary.BigEndian, uint32(w.count))       //nolint:gosec // Small numbers of the test.
	_ = binary.Write(&b, binary.BigEndian, uint32(w.store.Len())) //nolint:gosec // Small numbers of the test.
	b.Write(w.index.Bytes())
	b.Write(w.store.Bytes())
	return b.Bytes()
}

func (p testPackage) rpm() []byte {
	var out bytes.Buffer
	lead := make([]byte, 96)
	copy(lead, []byte{0xed, 0xab, 0xee, 0xdb, 3, 0})
	out.Write(lead)
	var signature rpmHeaderWriter
	signature.strings(1004, "signature")
	out.Write(signature.bytes())
	for out.Len()%8 != 0 {
		out.WriteByte(0)
	}
	var h rpmHeaderWriter
	h.strings(rpmTagName, p.name)
	h.strings(rpmTagVersion, p.version)
	h.strings(rpmTagRelease, p.release)
	h.strings(rpmTagArch, p.arch)
	var tags []int
	for name := range p.scripts {
		var tag int
		if _, err := fmt.Sscan(name, &tag); err != nil {
			panic(err)
		}
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	for _, tag := range tags {
		h.add(tag, 6, 1, append([]byte(p.scripts[fmt.Sprint(tag)]), 0))
	}
	var base, dirs, users, groups, links []string
	var indexes, modes, flags []int64
	var payload []testFile
	for _, f := range p.files {
		dir, name := path.Split(f.path)
		i := slices.Index(dirs, dir)
		if i < 0 {
			dirs, i = append(dirs, dir), len(dirs)
		}
		base, indexes = append(base, name), append(indexes, int64(i))
		mode := f.mode | 0o100000
		if f.dir {
			mode = f.mode | 0o040000
		} else {
			payload = append(payload, f)
		}
		modes, users, groups, links = append(modes, mode), append(users, f.owner), append(groups, f.owner), append(links, "")
		var flag int64
		if f.licence {
			flag = rpmFileLicence
		}
		flags = append(flags, flag)
	}
	h.ints(rpmTagFileModes, 3, modes...)
	h.strings(rpmTagFileLinkTos, links...)
	h.ints(rpmTagFileFlags, 4, flags...)
	h.strings(rpmTagFileUserName, users...)
	h.strings(rpmTagFileGroupName, groups...)
	h.strings(rpmTagRequireName, append(slices.Clone(p.depends), "rpmlib(CompressedFileNames)")...)
	h.ints(rpmTagDirIndexes, 4, indexes...)
	h.strings(rpmTagBaseNames, base...)
	h.strings(rpmTagDirNames, dirs...)
	h.strings(rpmTagPayloadFormat, "cpio")
	h.strings(rpmTagPayloadCompressor, "gzip")
	h.strings(rpmTagRecommendName, p.recommends...)
	out.Write(h.bytes())
	out.Write(testCpioGz(payload))
	return out.Bytes()
}

func testCpioGz(files []testFile) []byte {
	var b bytes.Buffer
	write := func(name string, mode int64, content []byte) {
		fmt.Fprintf(&b, "070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X", 0, mode, 0, 0, 1, 0, len(content), 0, 0, 0, 0, len(name)+1, 0)
		b.WriteString(name)
		b.WriteByte(0)
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
		b.Write(content)
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	for _, f := range files {
		write("."+f.path, f.mode|0o100000, f.content)
	}
	write("TRAILER!!!", 0, nil)
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	if _, err := compressed.Write(b.Bytes()); err != nil {
		panic(err)
	}
	if err := compressed.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// testInput is what the packages of the tests of release check hold.
func testInput() packageInput {
	return packageInput{
		binary: []byte("binary\n"), licence: []byte("licence\n"), notice: []byte("notice\n"),
		completions: map[packageSource][]byte{sourceBash: []byte("bash\n"), sourceZsh: []byte("zsh\n"), sourceFish: []byte("fish\n")},
	}
}

// goodPackage returns the package that nFPM writes for the configuration
// of dist.
func goodPackage(t *testing.T, f packageFormat, p platform, version string) testPackage {
	t.Helper()
	dir := t.TempDir()
	if err := testInput().stage(dir); err != nil {
		t.Fatalf("stage: got error %v, want none", err)
	}
	pkg, err := testPackageFromConfig(nfpmConfigFor(f, p, version, time.Unix(1798884000, 0), dir), f)
	if err != nil {
		t.Fatalf("testPackageFromConfig: got error %v, want none", err)
	}
	return pkg
}

// A package that holds what its requirement states passes the check, and
// every difference is named: a script, a further file or folder, a file
// that differs from the archive, a missing file, another mode or owner,
// another version, architecture or dependency, a licence file without its
// mark, and a folder of the licence that the package does not own.
//
// Spec: DST-013, DST-042
func TestCheckPackage(t *testing.T) {
	const version = "1.5.0-rc.1"
	amd64 := platform{"linux", "amd64"}
	fileIndex := func(pkg testPackage, p string) int {
		i := slices.IndexFunc(pkg.files, func(f testFile) bool { return f.path == p })
		if i < 0 {
			panic("no file " + p)
		}
		return i
	}
	tests := []struct {
		name   string
		format packageFormat
		change func(*testPackage)
		want   []string
	}{
		{name: "deb_good", format: formatDeb, change: func(*testPackage) {}},
		{name: "rpm_good", format: formatRPM, change: func(*testPackage) {}},
		{
			name: "deb_script", format: formatDeb,
			change: func(p *testPackage) { p.scripts = map[string]string{"postinst": "#!/bin/sh\n"} },
			want:   []string{"the package holds postinst, and a package holds no script (DST-013)"},
		},
		{
			name: "rpm_script", format: formatRPM,
			change: func(p *testPackage) { p.scripts = map[string]string{"1024": "/sbin/ldconfig"} },
			want:   []string{"the package holds %post, and a package holds no script (DST-042)"},
		},
		{
			name: "deb_further_file", format: formatDeb,
			change: func(p *testPackage) {
				p.files = append(p.files, testFile{path: "/etc/apt/sources.list.d/starshift.list", mode: 0o644, owner: "root", content: []byte("deb x\n")},
					testFile{path: "/etc/apt", mode: 0o755, dir: true, owner: "root"})
			},
			want: []string{
				"the package holds the file /etc/apt/sources.list.d/starshift.list, which is none of DST-013",
				"the package holds the folder /etc/apt, which is not one of its own (DST-013)",
			},
		},
		{
			name: "rpm_changed_binary", format: formatRPM,
			change: func(p *testPackage) { p.files[fileIndex(*p, "/usr/bin/starshift")].content = []byte("other\n") },
			want:   []string{"/usr/bin/starshift differs from its source, the binary of the archive for linux/amd64 (DST-042)"},
		},
		{
			name: "deb_changed_completion", format: formatDeb,
			change: func(p *testPackage) {
				p.files[fileIndex(*p, "/usr/share/zsh/vendor-completions/_starshift")].content = []byte("other\n")
			},
			want: []string{"/usr/share/zsh/vendor-completions/_starshift differs from its source, the completion script of zsh that the binary writes of the archive for linux/amd64 (DST-013)"},
		},
		{
			name: "deb_missing_copyright", format: formatDeb,
			change: func(p *testPackage) {
				p.files = slices.Delete(p.files, fileIndex(*p, "/usr/share/doc/starshift/copyright"), fileIndex(*p, "/usr/share/doc/starshift/copyright")+1)
			},
			want: []string{"the file /usr/share/doc/starshift/copyright is missing (DST-013)"},
		},
		{
			name: "rpm_mode_and_owner", format: formatRPM,
			change: func(p *testPackage) {
				i := fileIndex(*p, "/usr/bin/starshift")
				p.files[i].mode, p.files[i].owner = 0o4755, "builder"
			},
			want: []string{
				"/usr/bin/starshift belongs to builder:builder (0:0), not to root",
				"/usr/bin/starshift has the mode 4755, not 755",
			},
		},
		{
			name: "deb_fields", format: formatDeb,
			change: func(p *testPackage) {
				p.version, p.arch, p.depends, p.recommends = "1.5.0-rc.1", "arm64", []string{"openssh-client", "docker-ce"}, nil
			},
			want: []string{
				`the architecture is "arm64", not "amd64"`,
				`the list of dependencies is "openssh-client, docker-ce", not "openssh-client"`,
				`the list of recommended packages is "", not "git"`,
				`the version is "1.5.0-rc.1", not "1.5.0~rc.1"`,
			},
		},
		{
			name: "rpm_release", format: formatRPM,
			change: func(p *testPackage) { p.release = "2" },
			want:   []string{`the release is "2", not "1"`},
		},
		{
			name: "rpm_licence_mark", format: formatRPM,
			change: func(p *testPackage) { p.files[fileIndex(*p, "/usr/share/licenses/starshift/NOTICE")].licence = false },
			want:   []string{"/usr/share/licenses/starshift/NOTICE is marked as a licence: false, not true"},
		},
		{
			name: "rpm_licence_folder", format: formatRPM,
			change: func(p *testPackage) {
				p.files = slices.Delete(p.files, fileIndex(*p, "/usr/share/licenses/starshift"), fileIndex(*p, "/usr/share/licenses/starshift")+1)
			},
			want: []string{"the package does not own the folder /usr/share/licenses/starshift, which its removal would leave"},
		},
		{
			name: "rpm_foreign_folder", format: formatRPM,
			change: func(p *testPackage) {
				p.files = append(p.files, testFile{path: "/usr/share/zsh", mode: 0o755, dir: true, owner: "root"})
			},
			want: []string{"the package holds the folder /usr/share/zsh, which is not one of its own (DST-042)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pkg := goodPackage(t, tt.format, amd64, version)
			tt.change(&pkg)
			got := checkPackage(tt.format, amd64, version, pkg.bytes(), testInput().files())
			slices.Sort(got)
			slices.Sort(tt.want)
			if !slices.Equal(got, tt.want) {
				t.Errorf("checkPackage: got %q, want %q", got, tt.want)
			}
		})
	}
}

// A file that is no package of its format is named, and so is a payload
// that release check cannot read.
//
// Spec: DST-013, DST-042
func TestCheckPackage_Unreadable(t *testing.T) {
	amd64 := platform{"linux", "amd64"}
	rpm := goodPackage(t, formatRPM, amd64, "1.0.0").bytes()
	deb := goodPackage(t, formatDeb, amd64, "1.0.0").bytes()
	xz := bytes.Replace(rpm, []byte("gzip\x00"), []byte("xz\x00\x00\x00"), 1)
	tests := []struct {
		name    string
		format  packageFormat
		content []byte
		want    string
	}{
		{name: "deb_as_rpm", format: formatRPM, content: deb, want: "the package cannot be read: the file is no RPM package"},
		{name: "rpm_as_deb", format: formatDeb, content: rpm, want: "the package cannot be read: the file is no ar archive"},
		{name: "rpm_xz", format: formatRPM, content: xz, want: `the package cannot be read: the payload is compressed with "xz", not gzip`},
		{name: "deb_cut", format: formatDeb, content: deb[:len(deb)/2], want: "the package cannot be read: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkPackage(tt.format, amd64, "1.0.0", tt.content, testInput().files())
			if len(got) != 1 || !strings.HasPrefix(got[0], tt.want) {
				t.Errorf("checkPackage: got %q, want one problem that starts with %q", got, tt.want)
			}
		})
	}
}

// The versions and file names of the packages follow DST-002: the file name
// holds the version of the release as it is written, and the version that
// a package records orders a pre-release before its release.
//
// Spec: DST-002, DST-013, DST-042
func TestPackageNames(t *testing.T) {
	arm64 := platform{"linux", "arm64"}
	tests := []struct {
		format         packageFormat
		version        string
		file, recorded string
	}{
		{formatDeb, "1.4.2", "starshift_1.4.2_arm64.deb", "1.4.2"},
		{formatDeb, "1.5.0-rc.1", "starshift_1.5.0-rc.1_arm64.deb", "1.5.0~rc.1"},
		{formatRPM, "1.4.2", "starshift-1.4.2-1.aarch64.rpm", "1.4.2"},
		{formatRPM, "1.5.0-rc-2.1", "starshift-1.5.0-rc-2.1-1.aarch64.rpm", "1.5.0~rc_2.1"},
		{formatDeb, upgradeVersion, "starshift_0.0.0-0_arm64.deb", "0.0.0~0"},
	}
	for _, tt := range tests {
		if got := tt.format.fileName(tt.version, arm64); got != tt.file {
			t.Errorf("fileName(%s, %s): got %q, want %q", tt.format, tt.version, got, tt.file)
		}
		if got := tt.format.packageVersion(tt.version); got != tt.recorded {
			t.Errorf("packageVersion(%s, %s): got %q, want %q", tt.format, tt.version, got, tt.recorded)
		}
	}
}

// The configuration of nFPM fixes every input that would otherwise come
// from the machine: the times, the owners, the modes, the build host of an
// RPM package and the compression; and it names no script.
//
// Spec: DST-007, DST-013, DST-042
func TestNFPMConfig(t *testing.T) {
	at := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	for _, f := range packageFormats() {
		c := nfpmConfigFor(f, platform{"linux", "amd64"}, "1.0.0", at, "/staging")
		content, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("marshal: got error %v, want none", err)
		}
		text := string(content)
		if strings.Contains(text, `"scripts"`) || strings.Contains(text, `"signature"`) {
			t.Errorf("%s: got a configuration with a script or a signature: %s", f, text)
		}
		if c.MTime != "2027-01-02T10:00:00Z" || !c.DisableGlobbing {
			t.Errorf("%s: got the time %q and no globbing %t, want 2027-01-02T10:00:00Z and true", f, c.MTime, c.DisableGlobbing)
		}
		for _, content := range c.Contents {
			if content.FileInfo.MTime != c.MTime || content.FileInfo.Owner != "root" || content.FileInfo.Group != "root" || content.FileInfo.Mode == 0 {
				t.Errorf("%s: %s has the file information %+v, want the commit time, root and a mode", f, content.Destination, content.FileInfo)
			}
		}
		switch f {
		case formatRPM:
			if c.RPM == nil || c.RPM.BuildHost != packageBuildHost || c.RPM.Compression != "gzip" || c.Release != "1" {
				t.Errorf("rpm: got %+v and the release %q, want the build host %q, gzip and the release 1", c.RPM, c.Release, packageBuildHost)
			}
		case formatDeb:
			if c.Deb == nil || c.Deb.Compression != "gzip" || c.Release != "" {
				t.Errorf("deb: got %+v and the release %q, want gzip and no release", c.Deb, c.Release)
			}
		}
	}
}
