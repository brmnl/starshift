package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The packages of a release (DST-013, DST-042) are built by nFPM, the
// released binary that the Makefile pins (docs/design/design.md, section 1).
// Each package holds the binary of the archive of its architecture, the
// licence text and the notices file of that archive, and the completion
// scripts that the binary writes (CLI-039), at the paths of the table of
// its requirement. It holds no script that runs at installation or
// removal, and no signature of its own: checksums.txt, which lists it, is
// signed (DST-004).

const (
	// nfpmTimeout bounds one run of nFPM, and completionTimeout one run of
	// "starshift completion".
	nfpmTimeout       = 2 * time.Minute
	completionTimeout = 30 * time.Second

	// packageName is the name of the package in both formats.
	packageName = "starshift"
	// upgradeVersion is the version of the packages with which the package
	// tests start an upgrade: the lowest version of Semantic Versioning, so
	// that the package of every release is newer.
	upgradeVersion = "0.0.0-0"
	// upgradeDir holds those packages, beside the files of the release.
	upgradeDir = "upgrade"
	// stagingDir holds the files from which nFPM builds, while dist runs.
	stagingDir = "staging"

	// The fields of both formats.
	packageMaintainer = "The StarShift authors <https://github.com/" + repository + ">"
	packageHomepage   = "https://github.com/" + repository
	packageLicence    = "Apache-2.0"
	packageSummary    = "Deploys container images to Linux servers over SSH"
	packageDetail     = "starshift is a command-line tool that deploys container images to Linux\n" +
		"servers over SSH, with Docker Engine on the server."
	// packageBuildHost is the build host that an RPM package records, the
	// same on every machine.
	packageBuildHost = "reproducible"
)

// packageFormat is a format of a package: "deb" or "rpm".
type packageFormat string

const (
	formatDeb packageFormat = "deb"
	formatRPM packageFormat = "rpm"
)

// packageFormats returns the formats of the packages of a release.
func packageFormats() []packageFormat { return []packageFormat{formatDeb, formatRPM} }

// packagePlatforms returns the platforms of DST-001 for which a release has
// packages: those of Linux.
func packagePlatforms() []platform {
	var out []platform
	for _, p := range platforms() {
		if p.goos == "linux" {
			out = append(out, p)
		}
	}
	return out
}

// arch returns the name of the architecture of the platform in the format.
func (f packageFormat) arch(p platform) string {
	if f == formatRPM {
		return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[p.goarch]
	}
	return p.goarch
}

// fileName returns the file name of the package of a version for the
// platform (DST-002). The name holds the version of the release as it is
// written, also that of a pre-release.
func (f packageFormat) fileName(version string, p platform) string {
	if f == formatRPM {
		return fmt.Sprintf("%s-%s-1.%s.rpm", packageName, version, f.arch(p))
	}
	return fmt.Sprintf("%s_%s_%s.deb", packageName, version, f.arch(p))
}

// packageVersion returns the version that a package of the format records
// for a version of a release: the pre-release identifier follows a tilde,
// which both formats order before the version without it, so that
// 1.5.0-rc.1 is older than 1.5.0. An RPM package has the release 1, which
// is not part of this version; a hyphen is not allowed in the version of an
// RPM package, and nFPM writes an underscore for it.
func (f packageFormat) packageVersion(version string) string {
	core, pre, found := strings.Cut(version, "-")
	if !found {
		return version
	}
	if f == formatRPM {
		pre = strings.ReplaceAll(pre, "-", "_")
	}
	return core + "~" + pre
}

// kind describes a package of the format in its bill of materials.
func (f packageFormat) kind() string {
	if f == formatRPM {
		return "The RPM package"
	}
	return "The Debian package"
}

// dependencies returns the packages that a package of the format depends
// on and those that it recommends (DST-013, DST-042).
func (f packageFormat) dependencies() (depends, recommends []string) {
	if f == formatRPM {
		return []string{"openssh-clients"}, []string{"git"}
	}
	return []string{"openssh-client"}, []string{"git"}
}

// source is what a file of a package holds.
type packageSource string

const (
	sourceBinary  packageSource = "binary"
	sourceLicence packageSource = "LICENSE"
	sourceNotice  packageSource = "NOTICE"
	sourceBash    packageSource = "bash"
	sourceZsh     packageSource = "zsh"
	sourceFish    packageSource = "fish"
	// sourceCopyright is the copyright file of a Debian package: the
	// notices file followed by the licence text (debCopyright).
	sourceCopyright packageSource = "copyright"
)

// debCopyright returns the copyright file of a Debian package, which
// Debian Policy, section 12.5, asks for at /usr/share/doc/<package>/copyright
// with the copyright information and the licence: the notices file of the
// archive, an empty line and the licence text. The minimised images of
// Ubuntu install no other file of /usr/share/doc/.
func debCopyright(notice, licence []byte) []byte {
	out := append([]byte{}, notice...)
	out = append(out, '\n')
	return append(out, licence...)
}

// completionSources returns the sources that are completion scripts, with
// the shell that writes each.
func completionSources() []packageSource { return []packageSource{sourceBash, sourceZsh, sourceFish} }

// packageFile is a file that a package installs.
type packageFile struct {
	path    string
	mode    os.FileMode
	source  packageSource
	licence bool
}

// layout returns the files that a package of the format installs, in the
// places where the distributions of the format look for them: for Debian
// and Ubuntu the copyright file under /usr/share/doc/starshift/ and the
// completion script of Zsh in /usr/share/zsh/vendor-completions/, for the
// RPM-based distributions the licence text and the notices file under
// /usr/share/licenses/starshift/, marked as licences, and the completion
// script of Zsh in /usr/share/zsh/site-functions/.
func (f packageFormat) layout() []packageFile {
	common := []packageFile{
		{path: "/usr/bin/starshift", mode: 0o755, source: sourceBinary},
		{path: "/usr/share/bash-completion/completions/starshift", mode: 0o644, source: sourceBash},
		{path: "/usr/share/fish/vendor_completions.d/starshift.fish", mode: 0o644, source: sourceFish},
	}
	if f == formatRPM {
		return append(common,
			packageFile{path: "/usr/share/licenses/starshift/LICENSE", mode: 0o644, source: sourceLicence, licence: true},
			packageFile{path: "/usr/share/licenses/starshift/NOTICE", mode: 0o644, source: sourceNotice, licence: true},
			packageFile{path: "/usr/share/zsh/site-functions/_starshift", mode: 0o644, source: sourceZsh},
		)
	}
	return append(common,
		packageFile{path: "/usr/share/doc/starshift/copyright", mode: 0o644, source: sourceCopyright},
		packageFile{path: "/usr/share/zsh/vendor-completions/_starshift", mode: 0o644, source: sourceZsh},
	)
}

// ownedDirs returns the folders that a package of the format owns, so that
// its removal removes them when they are empty. A Debian package owns the
// folders of its files by the entries of its data archive; an RPM package
// owns the folders that it names, and the folder of its licence files is
// its own.
func (f packageFormat) ownedDirs() []string {
	if f == formatRPM {
		return []string{"/usr/share/licenses/starshift"}
	}
	return nil
}

// nfpmConfig is the configuration of nFPM for one package, written as JSON,
// which nFPM reads as YAML.
type nfpmConfig struct {
	Name            string        `json:"name"`
	Arch            string        `json:"arch"`
	Platform        string        `json:"platform"`
	Version         string        `json:"version"`
	VersionSchema   string        `json:"version_schema"`
	Release         string        `json:"release,omitempty"`
	Section         string        `json:"section,omitempty"`
	Priority        string        `json:"priority"`
	Maintainer      string        `json:"maintainer"`
	Description     string        `json:"description"`
	Vendor          string        `json:"vendor"`
	Homepage        string        `json:"homepage"`
	License         string        `json:"license"`
	MTime           string        `json:"mtime"`
	DisableGlobbing bool          `json:"disable_globbing"`
	Umask           int           `json:"umask"`
	Depends         []string      `json:"depends"`
	Recommends      []string      `json:"recommends"`
	Contents        []nfpmContent `json:"contents"`
	RPM             *nfpmRPM      `json:"rpm,omitempty"`
	Deb             *nfpmDeb      `json:"deb,omitempty"`
}

type nfpmContent struct {
	Source      string       `json:"src,omitempty"`
	Destination string       `json:"dst"`
	Type        string       `json:"type,omitempty"`
	FileInfo    nfpmFileInfo `json:"file_info"`
}

type nfpmFileInfo struct {
	Mode  int    `json:"mode"`
	MTime string `json:"mtime"`
	Owner string `json:"owner"`
	Group string `json:"group"`
}

type nfpmRPM struct {
	Summary     string `json:"summary"`
	BuildHost   string `json:"buildhost"`
	Compression string `json:"compression"`
}

type nfpmDeb struct {
	Compression string `json:"compression"`
}

// nfpmConfigFor returns the configuration of the package of the format for
// the platform, whose files lie in the folder files under the names of
// their sources. Every file time is the commit time, every file belongs to
// root, and the modes are explicit, so that nothing of the machine enters
// the package (DST-007). Both formats are compressed with gzip, which
// release check reads.
func nfpmConfigFor(f packageFormat, p platform, version string, at time.Time, files string) nfpmConfig {
	mtime := at.UTC().Format(time.RFC3339)
	depends, recommends := f.dependencies()
	c := nfpmConfig{
		Name: packageName, Arch: p.goarch, Platform: p.goos, Version: version, VersionSchema: "semver",
		Priority: "optional", Maintainer: packageMaintainer, Description: packageSummary + "\n" + packageDetail,
		Vendor: "The StarShift authors", Homepage: packageHomepage, License: packageLicence, MTime: mtime,
		DisableGlobbing: true, Umask: 0o022, Depends: depends, Recommends: recommends,
	}
	for _, d := range f.ownedDirs() {
		c.Contents = append(c.Contents, nfpmContent{
			Destination: d, Type: "dir",
			FileInfo: nfpmFileInfo{Mode: 0o755, MTime: mtime, Owner: "root", Group: "root"},
		})
	}
	for _, file := range f.layout() {
		content := nfpmContent{
			Source: filepath.Join(files, string(file.source)), Destination: file.path,
			FileInfo: nfpmFileInfo{Mode: int(file.mode), MTime: mtime, Owner: "root", Group: "root"},
		}
		if file.licence && f == formatRPM {
			content.Type = "license"
		}
		c.Contents = append(c.Contents, content)
	}
	switch f {
	case formatRPM:
		c.Release = "1"
		c.RPM = &nfpmRPM{Summary: packageSummary, BuildHost: packageBuildHost, Compression: "gzip"}
	case formatDeb:
		c.Section = "admin"
		c.Deb = &nfpmDeb{Compression: "gzip"}
	}
	return c
}

// packageInput is what the packages of a platform are built from.
type packageInput struct {
	binary, licence, notice []byte
	completions             map[packageSource][]byte
}

// files returns the content of every source of a package.
func (in packageInput) files() map[packageSource][]byte {
	files := map[packageSource][]byte{
		sourceBinary: in.binary, sourceLicence: in.licence, sourceNotice: in.notice,
		sourceCopyright: debCopyright(in.notice, in.licence),
	}
	for source, content := range in.completions {
		files[source] = content
	}
	return files
}

// stage writes the files of a package into a folder under the names of
// their sources.
func (in packageInput) stage(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // A folder below the one of the person who runs the command.
		return err
	}
	for source, content := range in.files() {
		if err := os.WriteFile(filepath.Join(dir, string(source)), content, 0o644); err != nil { //nolint:gosec // A file of a release is readable by everyone.
			return err
		}
	}
	return nil
}

// buildPackage writes the package of the format for the platform into the
// file target with nFPM, from the files that in holds.
func buildPackage(ctx context.Context, nfpm string, f packageFormat, p platform, version string, at time.Time, in packageInput, work, target string) error {
	files := filepath.Join(work, f.arch(p)+"-"+string(f)+"-"+version)
	if err := in.stage(files); err != nil {
		return err
	}
	config, err := json.MarshalIndent(nfpmConfigFor(f, p, version, at, files), "", "  ")
	if err != nil {
		return err
	}
	configFile := files + ".json"
	if err := os.WriteFile(configFile, config, 0o600); err != nil { //nolint:gosec // A file below the folder of the person who runs the command.
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nfpmTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, nfpm, "package", "--config", configFile, "--packager", string(f), "--target", target) //nolint:gosec // The program is an argument of the person who runs the command.
	cmd.Dir = work
	// nFPM reads SOURCE_DATE_EPOCH where no time is given; the
	// configuration gives every time. No other variable of the machine
	// reaches it.
	cmd.Env = []string{"SOURCE_DATE_EPOCH=" + strconv.FormatInt(at.Unix(), 10), "TMPDIR=" + work, "HOME=" + work}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("nfpm package %s for %s: %w: %s", f, p, err, strings.TrimSpace(output.String()))
	}
	return nil
}

// hostBinary returns the path of the binary of the build machine among the
// binaries of a release, which writes the completion scripts.
func hostBinary(binaries string) (string, error) {
	host := platform{runtime.GOOS, runtime.GOARCH}
	for _, p := range platforms() {
		if p == host {
			return filepath.Join(binaries, p.goos+"_"+p.goarch, binaryName), nil
		}
	}
	return "", fmt.Errorf("the completion scripts are written by the binary of the machine that builds the release, and %s is no platform of a release", host)
}

// completionScripts returns the completion script of each shell, as the
// binary writes it with "starshift completion <shell>" (CLI-039). The
// binary gets no variable of the environment and runs in an empty folder,
// so that nothing of the machine enters a script.
func completionScripts(ctx context.Context, binary string) (map[packageSource][]byte, error) {
	dir, err := os.MkdirTemp("", "starshift-completion-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	scripts := map[packageSource][]byte{}
	for _, shell := range completionSources() {
		run, cancel := context.WithTimeout(ctx, completionTimeout)
		cmd := exec.CommandContext(run, binary, "completion", string(shell)) //nolint:gosec // The binary is one of the release.
		cmd.Dir = dir
		cmd.Env = []string{}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		script, err := cmd.Output()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("starshift completion %s: %w: %s", shell, err, strings.TrimSpace(stderr.String()))
		}
		if len(script) == 0 {
			return nil, fmt.Errorf("starshift completion %s wrote nothing", shell)
		}
		scripts[shell] = script
	}
	return scripts, nil
}

// buildPackages writes the packages of every Linux platform into the folder
// assets, and the packages of the version upgradeVersion, with which the
// package tests start an upgrade, into the folder upgrade. inputs holds the
// files of each platform.
func buildPackages(ctx context.Context, nfpm, version string, at time.Time, inputs map[platform]packageInput, work, assets, upgrade string) error {
	for _, p := range packagePlatforms() {
		for _, f := range packageFormats() {
			if err := buildPackage(ctx, nfpm, f, p, version, at, inputs[p], work, filepath.Join(assets, f.fileName(version, p))); err != nil {
				return err
			}
			if err := buildPackage(ctx, nfpm, f, p, upgradeVersion, at, inputs[p], work, filepath.Join(upgrade, f.fileName(upgradeVersion, p))); err != nil {
				return err
			}
		}
	}
	return nil
}
