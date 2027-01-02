package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// maxBinary is the greatest size of an uncompressed binary (DST-001).
	maxBinary = 32 << 20
	// loadCodeSignature is the load command of a Mach-O file that holds
	// its code signature.
	loadCodeSignature macho.LoadCmd = 0x1d
)

// darwinLibraries returns the system libraries that the Go toolchain links
// into a macOS binary built without cgo, which DST-001 allows: the C
// library and the resolver (F-767), and the two frameworks through which
// the standard library reads the certificates of the system (F-1280).
func darwinLibraries() []string {
	return []string{
		"/usr/lib/libSystem.B.dylib",
		"/usr/lib/libresolv.9.dylib",
		"/System/Library/Frameworks/CoreFoundation.framework/Versions/A/CoreFoundation",
		"/System/Library/Frameworks/Security.framework/Versions/A/Security",
	}
}

// checksumLine is a line of checksums.txt.
var checksumLine = regexp.MustCompile(`^([0-9a-f]{64})  ([^/\s][^/]*)$`)

// runCheck checks the files of a release that dist wrote.
func runCheck(ctx context.Context, out io.Writer, repo, version, dir string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("-dir is needed")
	}
	schemas, err := fs.Glob(os.DirFS(filepath.Join(repo, schemaDir)), "*.schema.json")
	if err != nil {
		return err
	}
	problems, summary, err := checkAssets(ctx, os.DirFS(filepath.Join(dir, assetsDir)), version, schemas)
	if err != nil {
		return err
	}
	problems = append(problems, checkInstallScript(repo, filepath.Join(dir, assetsDir))...)
	found, err := checkSourceArchive(ctx, repo, version, filepath.Join(dir, assetsDir))
	if err != nil {
		return fmt.Errorf("the check of the source archive: %w", err)
	}
	problems = append(problems, found...)
	if _, err := io.WriteString(out, summary); err != nil {
		return err
	}
	return report(out, problems)
}

// checkAssets checks the files of a release in a folder and returns the
// problems found and a summary of what was checked: the archives, the
// packages and their bills of materials, the schema files and
// checksums.txt.
func checkAssets(ctx context.Context, assets fs.FS, version string, schemas []string) ([]string, string, error) {
	var problems []string
	var summary strings.Builder
	want := []string{checksumFile}
	for _, p := range platforms() {
		want = append(want, p.archiveName(version), p.archiveName(version)+".spdx.json")
	}
	for _, p := range packagePlatforms() {
		for _, f := range packageFormats() {
			want = append(want, f.fileName(version, p), f.fileName(version, p)+".spdx.json")
		}
	}
	want = append(want, sourceArchiveName(version))
	want = append(want, schemas...)
	want = append(want, installScript)
	entries, err := fs.ReadDir(assets, ".")
	if err != nil {
		return nil, "", err
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		if !slices.Contains(want, entry.Name()) && entry.Name() != bundleFile {
			problems = append(problems, entry.Name()+" is no file of a release (DST-002)")
		}
	}
	for _, name := range want {
		if !slices.Contains(names, name) {
			problems = append(problems, "the file "+name+" is missing (DST-002)")
		}
	}
	switch sums, err := fs.ReadFile(assets, checksumFile); {
	case errors.Is(err, fs.ErrNotExist):
		// The missing file is a problem already.
	case err != nil:
		return nil, "", err
	default:
		problems = append(problems, checkChecksums(assets, sums, names)...)
	}
	for _, p := range platforms() {
		name := p.archiveName(version)
		archive, err := fs.ReadFile(assets, name)
		if err != nil {
			continue
		}
		document, err := fs.ReadFile(assets, name+".spdx.json")
		if err != nil {
			continue
		}
		found, line := checkArchive(p, version, archive, document)
		for _, f := range found {
			problems = append(problems, name+": "+f)
		}
		summary.WriteString(line)
	}
	found, lines := checkPackages(ctx, assets, version)
	problems = append(problems, found...)
	summary.WriteString(lines)
	return problems, summary.String(), nil
}

// checkInstallScript returns a problem when the install script of the
// release is not the file of the repository (DST-045). A missing file is
// a problem of checkAssets.
func checkInstallScript(repo, assets string) []string {
	want, err := os.ReadFile(filepath.Join(repo, installScript)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return []string{"the install script of the repository cannot be read: " + err.Error()}
	}
	got, err := os.ReadFile(filepath.Join(assets, installScript)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return nil
	}
	if !bytes.Equal(got, want) {
		return []string{installScript + " differs from the file of the repository (DST-045)"}
	}
	return nil
}

// checkChecksums checks checksums.txt: one line in the form of sha256sum
// for every file of the release except itself and the signature bundle,
// in the order of the names, each with the checksum of the file (DST-003).
func checkChecksums(assets fs.FS, sums []byte, names []string) []string {
	var problems, listed []string
	scanner := bufio.NewScanner(bytes.NewReader(sums))
	for number := 1; scanner.Scan(); number++ {
		m := checksumLine.FindStringSubmatch(scanner.Text())
		if m == nil {
			problems = append(problems, fmt.Sprintf("checksums.txt, line %d: %q is not in the form of sha256sum (DST-003)", number, scanner.Text()))
			continue
		}
		listed = append(listed, m[2])
		content, err := fs.ReadFile(assets, m[2])
		if err != nil {
			problems = append(problems, fmt.Sprintf("checksums.txt, line %d: %s cannot be read: %v", number, m[2], err))
			continue
		}
		if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != m[1] {
			problems = append(problems, fmt.Sprintf("checksums.txt, line %d: %s has another checksum (DST-003)", number, m[2]))
		}
	}
	if !slices.IsSorted(listed) {
		problems = append(problems, "checksums.txt does not list the files in the order of their names")
	}
	for _, name := range names {
		if name != checksumFile && name != bundleFile && !slices.Contains(listed, name) {
			problems = append(problems, "checksums.txt has no line for "+name+" (DST-003)")
		}
	}
	for _, name := range listed {
		if name == checksumFile || name == bundleFile {
			problems = append(problems, "checksums.txt lists "+name)
		}
	}
	return problems
}

// checkArchive checks one archive and its bill of materials: the archive
// holds the binary, LICENSE and NOTICE at its top level (DST-002, DST-033);
// the binary is not larger than DST-001 allows, is linked as DST-001
// states and records the version of the release; the bill of materials
// names the modules and the toolchain that the binary records (DST-005);
// and the notices name every module (DST-033). It returns the problems
// and a line for the summary.
func checkArchive(p platform, version string, archive, document []byte) ([]string, string) {
	entries, err := readArchive(archive)
	if err != nil {
		return []string{"the archive cannot be read: " + err.Error()}, ""
	}
	var problems []string
	var got []string
	files := map[string][]byte{}
	for _, e := range entries {
		got = append(got, fmt.Sprintf("%s %o", e.header.Name, e.header.Mode))
		files[e.header.Name] = e.content
		if e.header.Typeflag != '0' || e.header.Uid != 0 || e.header.Gid != 0 {
			problems = append(problems, e.header.Name+" is not a regular file of the owner 0")
		}
	}
	if want := []string{binaryName + " 755", "LICENSE 644", "NOTICE 644"}; !slices.Equal(got, want) {
		problems = append(problems, fmt.Sprintf("the archive holds %q, not %q (DST-002, DST-033)", got, want))
	}
	binary := files[binaryName]
	if binary == nil {
		return problems, ""
	}
	if len(binary) > maxBinary {
		problems = append(problems, fmt.Sprintf("the binary has %d bytes, more than the 32 MiB of DST-001", len(binary)))
	}
	libraries, linkProblems := linkedLibraries(p, binary)
	problems = append(problems, linkProblems...)
	info, err := buildinfo.Read(bytes.NewReader(binary))
	if err != nil {
		return append(problems, "the binary records no build information: "+err.Error()), ""
	}
	if info.Main.Version != "v"+version {
		problems = append(problems, fmt.Sprintf("the binary records the version %q, not v%s", info.Main.Version, version))
	}
	var recorded []string
	for _, m := range info.Deps {
		recorded = append(recorded, m.Path+" "+m.Version)
	}
	slices.Sort(recorded)
	stated, toolchain, err := sbomModules(document)
	if err != nil {
		return append(problems, "the bill of materials: "+err.Error()), ""
	}
	slices.Sort(stated)
	if !slices.Equal(stated, recorded) {
		problems = append(problems, fmt.Sprintf("the bill of materials names the modules %q, the binary %q (DST-005)", stated, recorded))
	}
	if toolchain != info.GoVersion {
		problems = append(problems, fmt.Sprintf("the bill of materials names the toolchain %q, the binary %q (DST-005)", toolchain, info.GoVersion))
	}
	notices := string(files["NOTICE"])
	for _, m := range recorded {
		if !strings.Contains(notices, "\n"+moduleLine+m+"\n") {
			problems = append(problems, "NOTICE has no entry for the module "+m+" (DST-033)")
		}
	}
	line := fmt.Sprintf("%s: %d bytes, %s, %s, %d modules in the bill of materials and in NOTICE\n",
		p, len(binary), libraries, info.GoVersion, len(recorded))
	return problems, line
}

// linkedLibraries returns a description of the libraries that a binary is
// linked against and the problems against DST-001: a Linux binary is
// statically linked, with no interpreter and no library; a macOS binary
// imports no library but those of darwinLibraries and carries a code
// signature, which the linker makes ad hoc (F-767).
func linkedLibraries(p platform, binary []byte) (string, []string) {
	switch p.goos {
	case "linux":
		f, err := elf.NewFile(bytes.NewReader(binary))
		if err != nil {
			return "", []string{"the binary is no ELF file: " + err.Error()}
		}
		var problems []string
		for _, prog := range f.Progs {
			if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
				problems = append(problems, fmt.Sprintf("the binary has the program header %s, so it is not statically linked (DST-001)", prog.Type))
			}
		}
		libraries, err := f.ImportedLibraries()
		if err != nil {
			problems = append(problems, "the libraries of the binary cannot be read: "+err.Error())
		}
		for _, l := range libraries {
			problems = append(problems, "the binary is linked against "+l+" (DST-001)")
		}
		if want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[p.goarch]; f.Machine != want {
			problems = append(problems, fmt.Sprintf("the binary is for %s, not %s", f.Machine, want))
		}
		return "statically linked", problems
	case "darwin":
		f, err := macho.NewFile(bytes.NewReader(binary))
		if err != nil {
			return "", []string{"the binary is no Mach-O file: " + err.Error()}
		}
		var problems []string
		libraries, err := f.ImportedLibraries()
		if err != nil {
			problems = append(problems, "the libraries of the binary cannot be read: "+err.Error())
		}
		for _, l := range libraries {
			if !slices.Contains(darwinLibraries(), l) {
				problems = append(problems, "the binary is linked against "+l+", which DST-001 does not allow")
			}
		}
		signed := false
		for _, l := range f.Loads {
			raw := l.Raw()
			if len(raw) >= 4 && macho.LoadCmd(f.ByteOrder.Uint32(raw)) == loadCodeSignature {
				signed = true
			}
		}
		if !signed {
			problems = append(problems, "the binary carries no code signature (DST-001-4)")
		}
		if f.Cpu != macho.CpuArm64 {
			problems = append(problems, fmt.Sprintf("the binary is for %s, not arm64", f.Cpu))
		}
		return "linked against " + strings.Join(libraries, " and ") + ", signed", problems
	default:
		return "", []string{"no check for the platform " + p.String()}
	}
}
