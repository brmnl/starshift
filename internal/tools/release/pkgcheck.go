package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// archiveFiles returns the files of the archive of a platform by name, or
// nil when the archive cannot be read, which checkArchive reports.
func archiveFiles(assets fs.FS, version string, p platform) map[string][]byte {
	archive, err := fs.ReadFile(assets, p.archiveName(version))
	if err != nil {
		return nil
	}
	entries, err := readArchive(archive)
	if err != nil {
		return nil
	}
	files := map[string][]byte{}
	for _, e := range entries {
		files[e.header.Name] = e.content
	}
	return files
}

// archivedCompletions returns the completion scripts that the binary of the
// archive of the machine that runs the check writes, which every package
// holds (CLI-039).
func archivedCompletions(ctx context.Context, assets fs.FS, version string) (map[packageSource][]byte, error) {
	host := platform{runtime.GOOS, runtime.GOARCH}
	if !slices.Contains(platforms(), host) {
		return nil, fmt.Errorf("the check runs the binary of its own platform to compare the completion scripts, and %s is no platform of a release", host)
	}
	binary := archiveFiles(assets, version, host)[binaryName]
	if binary == nil {
		return nil, fmt.Errorf("the archive of %s holds no binary, which writes the completion scripts", host)
	}
	dir, err := os.MkdirTemp("", "starshift-check-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, binaryName)
	if err := os.WriteFile(file, binary, 0o700); err != nil { //nolint:gosec // The binary is run once by the check.
		return nil, err
	}
	return completionScripts(ctx, file)
}

// checkPackages checks the packages of a release and their bills of
// materials (DST-005, DST-013, DST-042): each holds exactly the files of
// the layout of its format, which are the binary, the licence text and the
// notices of the archive of its architecture and the completion scripts
// that the binary writes, owned by root with the modes of the layout; it
// records the name, the version, the architecture and the dependencies of
// its requirement; it holds no script; and its bill of materials names the
// modules and the toolchain of its binary. It returns the problems and a
// line of the summary for each package.
func checkPackages(ctx context.Context, assets fs.FS, version string) ([]string, string) {
	var problems []string
	var summary strings.Builder
	completions, err := archivedCompletions(ctx, assets, version)
	if err != nil {
		return []string{"the completion scripts of the packages cannot be compared: " + err.Error()}, ""
	}
	for _, p := range packagePlatforms() {
		files := archiveFiles(assets, version, p)
		if files == nil {
			// The archive is reported by checkArchive.
			continue
		}
		want := packageInput{binary: files[binaryName], licence: files["LICENSE"], notice: files["NOTICE"], completions: completions}.files()
		for _, f := range packageFormats() {
			name := f.fileName(version, p)
			content, err := fs.ReadFile(assets, name)
			if err != nil {
				// A missing file is a problem already.
				continue
			}
			found := checkPackage(f, p, version, content, want)
			if document, err := fs.ReadFile(assets, name+".spdx.json"); err == nil {
				found = append(found, checkPackageSBOM(want[sourceBinary], document)...)
			}
			for _, problem := range found {
				problems = append(problems, name+": "+problem)
			}
			fmt.Fprintf(&summary, "%s: %d bytes, the files of the archive for %s and the completion scripts, no script\n", name, len(content), p)
		}
	}
	return problems, summary.String()
}

// checkPackage checks one package against the files that it must hold.
func checkPackage(f packageFormat, p platform, version string, content []byte, want map[packageSource][]byte) []string {
	read := readDeb
	if f == formatRPM {
		read = readRPM
	}
	pkg, err := read(content)
	if err != nil {
		return []string{"the package cannot be read: " + err.Error()}
	}
	requirement := "DST-013"
	if f == formatRPM {
		requirement = "DST-042"
	}
	var problems []string
	expect := func(what, got, want string) {
		if got != want {
			problems = append(problems, fmt.Sprintf("the %s is %q, not %q", what, got, want))
		}
	}
	expect("name", pkg.name, packageName)
	expect("version", pkg.version, f.packageVersion(version))
	expect("architecture", pkg.arch, f.arch(p))
	if f == formatRPM {
		expect("release", pkg.release, "1")
	}
	depends, recommends := f.dependencies()
	expect("list of dependencies", strings.Join(pkg.depends, ", "), strings.Join(depends, ", "))
	expect("list of recommended packages", strings.Join(pkg.recommends, ", "), strings.Join(recommends, ", "))
	for _, s := range pkg.scripts {
		problems = append(problems, fmt.Sprintf("the package holds %s, and a package holds no script (%s)", s, requirement))
	}
	layout := map[string]packageFile{}
	var ancestors []string
	for _, file := range f.layout() {
		layout[file.path] = file
		for d := path.Dir(file.path); d != "/"; d = path.Dir(d) {
			ancestors = append(ancestors, d)
		}
	}
	seen := map[string]bool{}
	for _, e := range pkg.entries {
		if e.owner != "root" || e.group != "root" || e.uid != 0 || e.gid != 0 {
			problems = append(problems, fmt.Sprintf("%s belongs to %s:%s (%d:%d), not to root", e.path, e.owner, e.group, e.uid, e.gid))
		}
		switch {
		case e.dir:
			allowed := slices.Contains(f.ownedDirs(), e.path) || (f == formatDeb && (e.path == "/" || slices.Contains(ancestors, e.path)))
			if !allowed {
				problems = append(problems, fmt.Sprintf("the package holds the folder %s, which is not one of its own (%s)", e.path, requirement))
			}
			if e.mode != 0o755 {
				problems = append(problems, fmt.Sprintf("the folder %s has the mode %o, not 755", e.path, e.mode))
			}
			seen[e.path] = true
		case e.regular:
			file, found := layout[e.path]
			if !found {
				problems = append(problems, fmt.Sprintf("the package holds the file %s, which is none of %s", e.path, requirement))
				continue
			}
			seen[e.path] = true
			if e.mode != int64(file.mode) {
				problems = append(problems, fmt.Sprintf("%s has the mode %o, not %o", e.path, e.mode, file.mode))
			}
			if !bytes.Equal(e.content, want[file.source]) {
				problems = append(problems, fmt.Sprintf("%s differs from its source, %s of the archive for %s (%s)", e.path, describeSource(file.source), p, requirement))
			}
			if f == formatRPM && e.licence != file.licence {
				problems = append(problems, fmt.Sprintf("%s is marked as a licence: %t, not %t", e.path, e.licence, file.licence))
			}
		default:
			problems = append(problems, fmt.Sprintf("the package holds %s, which is neither a file nor a folder", e.path))
		}
	}
	for _, file := range f.layout() {
		if !seen[file.path] {
			problems = append(problems, fmt.Sprintf("the file %s is missing (%s)", file.path, requirement))
		}
	}
	for _, d := range f.ownedDirs() {
		if !seen[d] {
			problems = append(problems, fmt.Sprintf("the package does not own the folder %s, which its removal would leave", d))
		}
	}
	return problems
}

// describeSource names the source of a file of a package in a problem.
func describeSource(s packageSource) string {
	switch s {
	case sourceBinary:
		return "the binary"
	case sourceLicence, sourceNotice:
		return string(s)
	case sourceCopyright:
		return "NOTICE and LICENSE"
	default:
		return "the completion script of " + string(s) + " that the binary writes"
	}
}

// checkPackageSBOM checks that the bill of materials of a package names the
// modules and the toolchain that its binary records (DST-005).
func checkPackageSBOM(binary, document []byte) []string {
	info, err := buildinfo.Read(bytes.NewReader(binary))
	if err != nil {
		return []string{"the binary records no build information: " + err.Error()}
	}
	var recorded []string
	for _, m := range info.Deps {
		recorded = append(recorded, m.Path+" "+m.Version)
	}
	stated, toolchain, err := sbomModules(document)
	if err != nil {
		return []string{"the bill of materials: " + err.Error()}
	}
	slices.Sort(recorded)
	slices.Sort(stated)
	var problems []string
	if !slices.Equal(stated, recorded) {
		problems = append(problems, fmt.Sprintf("the bill of materials names the modules %q, the binary %q (DST-005)", stated, recorded))
	}
	if toolchain != info.GoVersion {
		problems = append(problems, fmt.Sprintf("the bill of materials names the toolchain %q, the binary %q (DST-005)", toolchain, info.GoVersion))
	}
	return problems
}
