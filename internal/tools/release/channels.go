package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

// The channels of a release outside GitHub: the formula of the Homebrew
// tap (DST-041) and the package starshift-bin of the Arch User Repository
// (DST-012). Both are written from a template of this folder and the
// checksums.txt of the release, and only for a release without a
// pre-release identifier (DST-010).

//go:embed channels/starshift.rb.tmpl channels/PKGBUILD.tmpl
var channelTemplates embed.FS

const (
	// releasesBase is the address of the releases of the repository.
	releasesBase = "https://github.com/" + repository
	// homePage is the address of the project.
	homePage = "https://github.com/" + repository
	// description describes the program in the formula and the package.
	description = "Deploys container images to Linux servers over SSH"
	// aurPackage is the name of the package in the Arch User Repository.
	aurPackage = "starshift-bin"
)

// safeURL is the form of a base address that a formula takes: HTTPS, or a
// local folder for the test of the formula, with no character that a
// string of Ruby or a word of the shell would read otherwise.
var safeURL = regexp.MustCompile(`^(https://[A-Za-z0-9.-]+(:[0-9]+)?|file://)(/[A-Za-z0-9._~%-]+)*$`)

// channelVersion returns an error when version is no version of a release
// that the channels outside GitHub take.
func channelVersion(version string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if strings.Contains(version, "-") {
		return fmt.Errorf("-version: %s is a pre-release, which goes to neither the Homebrew tap nor the Arch User Repository (DST-010)", version)
	}
	return nil
}

// listedSum returns the checksum of a file of a release in dir, as the
// checksums.txt of dir lists it, after it checked the file against it: a
// channel holds only files that checksums.txt lists (DST-010).
func listedSum(dir, name string) (string, error) {
	sums, err := os.ReadFile(filepath.Join(dir, checksumFile)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return "", err
	}
	want := ""
	scanner := bufio.NewScanner(bytes.NewReader(sums))
	for scanner.Scan() {
		m := checksumLine.FindStringSubmatch(scanner.Text())
		if m != nil && m[2] == name {
			if want != "" {
				return "", fmt.Errorf("%s lists %s twice", checksumFile, name)
			}
			want = m[1]
		}
	}
	if want == "" {
		return "", fmt.Errorf("%s has no line for %s: a channel holds only files that it lists", checksumFile, name)
	}
	content, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // The name is one of a release.
	if err != nil {
		return "", err
	}
	if sum := sha256.Sum256(content); hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("%s has another checksum than %s lists", name, checksumFile)
	}
	return want, nil
}

// downloadURL returns the address of a file of a release below base.
func downloadURL(base, version, name string) string {
	return base + "/releases/download/v" + version + "/" + name
}

// runFormula writes the formula of the Homebrew tap for a release in dir
// (DST-041). base replaces the address of the releases, for the test of
// the formula with the files of a run.
func runFormula(out io.Writer, version, dir, base string) error {
	if err := channelVersion(version); err != nil {
		return err
	}
	if !safeURL.MatchString(base) {
		return fmt.Errorf("-base-url: %q is no address with https:// or file:// that a formula takes", base)
	}
	formula, err := formulaText(version, dir, base)
	if err != nil {
		return err
	}
	_, err = out.Write(formula)
	return err
}

// formulaText returns the formula of a release in dir.
func formulaText(version, dir, base string) ([]byte, error) {
	name := platform{"darwin", "arm64"}.archiveName(version)
	sum, err := listedSum(dir, name)
	if err != nil {
		return nil, err
	}
	return render("channels/starshift.rb.tmpl", map[string]string{
		"Version": version, "URL": downloadURL(base, version, name), "SHA256": sum,
	})
}

// aurPackageDefinition is what the PKGBUILD and the .SRCINFO of
// starshift-bin state.
type aurPackageDefinition struct {
	Version, Description, Home string
	Optional                   []string
	SourceAmd64, SourceArm64   string
	SumAmd64, SumArm64         string
}

// runAUR writes PKGBUILD and .SRCINFO of the package starshift-bin for a
// release in dir into the folder out (DST-012).
func runAUR(stdout io.Writer, version, dir, out string) error {
	if err := channelVersion(version); err != nil {
		return err
	}
	if out == "" {
		return errors.New("-out is needed")
	}
	pkgbuild, srcinfo, err := aurFiles(version, dir)
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0o750); err != nil { //nolint:gosec // The folder is an argument of the person who runs the command.
		return fmt.Errorf("-out: %w", err)
	}
	for name, content := range map[string][]byte{"PKGBUILD": pkgbuild, ".SRCINFO": srcinfo} {
		if err := os.WriteFile(filepath.Join(out, name), content, 0o644); err != nil { //nolint:gosec // A file of a public package.
			return err
		}
	}
	_, err = fmt.Fprintf(stdout, "wrote PKGBUILD and .SRCINFO of %s %s into %s\n", aurPackage, version, out)
	return err
}

// aurFiles returns PKGBUILD and .SRCINFO of a release in dir.
func aurFiles(version, dir string) ([]byte, []byte, error) {
	d := aurPackageDefinition{
		Version: version, Description: description, Home: homePage,
		Optional: []string{"git: sources and versions from Git", "docker: builds of images", "docker-buildx: builds of images"},
	}
	for _, p := range []struct {
		goarch      string
		source, sum *string
	}{{"amd64", &d.SourceAmd64, &d.SumAmd64}, {"arm64", &d.SourceArm64, &d.SumArm64}} {
		name := platform{"linux", p.goarch}.archiveName(version)
		sum, err := listedSum(dir, name)
		if err != nil {
			return nil, nil, err
		}
		*p.source, *p.sum = downloadURL(releasesBase, version, name), sum
	}
	pkgbuild, err := render("channels/PKGBUILD.tmpl", d)
	if err != nil {
		return nil, nil, err
	}
	return pkgbuild, srcinfo(d), nil
}

// srcinfo returns the .SRCINFO of the package, in the form and the order
// of the fields that "makepkg --printsrcinfo" writes for its PKGBUILD
// (F-1138).
func srcinfo(d aurPackageDefinition) []byte {
	var b bytes.Buffer
	field := func(key, value string) { fmt.Fprintf(&b, "\t%s = %s\n", key, value) }
	fmt.Fprintf(&b, "pkgbase = %s\n", aurPackage)
	field("pkgdesc", d.Description)
	field("pkgver", d.Version)
	field("pkgrel", "1")
	field("url", d.Home)
	field("arch", "x86_64")
	field("arch", "aarch64")
	field("license", "Apache-2.0")
	field("depends", "openssh")
	for _, o := range d.Optional {
		field("optdepends", o)
	}
	field("provides", "starshift")
	field("conflicts", "starshift")
	field("options", "!strip")
	field("options", "!debug")
	field("source_x86_64", d.SourceAmd64)
	field("sha256sums_x86_64", d.SumAmd64)
	field("source_aarch64", d.SourceArm64)
	field("sha256sums_aarch64", d.SumArm64)
	fmt.Fprintf(&b, "\npkgname = %s\n", aurPackage)
	return b.Bytes()
}

// render fills a template of the channels with data.
func render(name string, data any) ([]byte, error) {
	t, err := template.New(filepath.Base(name)).Option("missingkey=error").ParseFS(channelTemplates, name)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
