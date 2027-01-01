package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// switchModule is the main module of the program of the image.
const switchModule = "github.com/brmnl/starshift/caddy"

// runComparePrograms checks gate G5 of DST-044 for two programs: the program
// of the image and the official program of the same Caddy version.
func runComparePrograms(out io.Writer, ours, official string) error {
	if ours == "" || official == "" {
		return errors.New("-ours and -official are needed")
	}
	our, err := buildinfo.ReadFile(ours)
	if err != nil {
		return fmt.Errorf("%s: %w", ours, err)
	}
	their, err := buildinfo.ReadFile(official)
	if err != nil {
		return fmt.Errorf("%s: %w", official, err)
	}
	if problems := comparePrograms(our, their); len(problems) > 0 {
		return fmt.Errorf("the program is not the official program with the switch module:\n  %s", strings.Join(problems, "\n  "))
	}
	_, err = fmt.Fprintf(out, "%d of %d modules are identical in path, version and checksum, and the switch module is the one addition.\n", len(their.Deps), len(their.Deps))
	return err
}

// comparePrograms returns how the program of the image differs from the
// official program beyond the switch module: every module of the official
// program is in the program of the image with the same path, version and
// checksum, and the program of the image has no other module; its main
// module is the switch module; no module is replaced; and the build settings
// that decide the content are the same.
func comparePrograms(ours, official *debug.BuildInfo) []string {
	var problems []string
	if ours.Main.Path != switchModule {
		problems = append(problems, fmt.Sprintf("the main module is %s, not %s", ours.Main.Path, switchModule))
	}
	line := func(m *debug.Module) string { return m.Path + " " + m.Version + " " + m.Sum }
	index := func(info *debug.BuildInfo, name string) map[string]string {
		lines := map[string]string{}
		for _, m := range info.Deps {
			if m.Replace != nil {
				problems = append(problems, fmt.Sprintf("%s replaces %s with %s", name, m.Path, line(m.Replace)))
			}
			if m.Sum == "" {
				problems = append(problems, fmt.Sprintf("%s holds %s %s without a checksum", name, m.Path, m.Version))
			}
			lines[m.Path] = line(m)
		}
		return lines
	}
	our, their := index(ours, "the program"), index(official, "the official program")
	for path, want := range their {
		switch got, found := our[path]; {
		case !found:
			problems = append(problems, "the program lacks "+want)
		case got != want:
			problems = append(problems, "the program holds "+got+", the official program "+want)
		}
	}
	for path, got := range our {
		if _, found := their[path]; !found {
			problems = append(problems, "the program adds "+got)
		}
	}
	settings := func(info *debug.BuildInfo) map[string]string {
		values := map[string]string{}
		for _, s := range info.Settings {
			values[s.Key] = s.Value
		}
		return values
	}
	ourSettings, theirSettings := settings(ours), settings(official)
	for _, key := range []string{"-tags", "-trimpath", "CGO_ENABLED", "GOOS", "GOARCH", "-buildmode", "-compiler"} {
		if ourSettings[key] != theirSettings[key] {
			problems = append(problems, fmt.Sprintf("the build setting %s is %q, in the official program %q", key, ourSettings[key], theirSettings[key]))
		}
	}
	slices.Sort(problems)
	return problems
}

// spdxPackage is a package of a bill of materials in the format SPDX 2.3.
type spdxPackage struct {
	SPDXID           string        `json:"SPDXID"`
	Name             string        `json:"name"`
	VersionInfo      string        `json:"versionInfo,omitempty"`
	DownloadLocation string        `json:"downloadLocation"`
	FilesAnalyzed    bool          `json:"filesAnalyzed"`
	LicenseConcluded string        `json:"licenseConcluded"`
	LicenseDeclared  string        `json:"licenseDeclared"`
	CopyrightText    string        `json:"copyrightText"`
	Comment          string        `json:"comment,omitempty"`
	ExternalRefs     []spdxRef     `json:"externalRefs,omitempty"`
	Checksums        []spdxSummary `json:"checksums,omitempty"`
}

type spdxRef struct {
	Category string `json:"referenceCategory"`
	Type     string `json:"referenceType"`
	Locator  string `json:"referenceLocator"`
}

type spdxSummary struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"checksumValue"`
}

type spdxRelationship struct {
	Element string `json:"spdxElementId"`
	Type    string `json:"relationshipType"`
	Related string `json:"relatedSpdxElement"`
}

type spdxDocument struct {
	SPDXVersion       string `json:"spdxVersion"`
	DataLicense       string `json:"dataLicense"`
	SPDXID            string `json:"SPDXID"`
	Name              string `json:"name"`
	DocumentNamespace string `json:"documentNamespace"`
	CreationInfo      struct {
		Created  string   `json:"created"`
		Creators []string `json:"creators"`
	} `json:"creationInfo"`
	Packages      []spdxPackage      `json:"packages"`
	Relationships []spdxRelationship `json:"relationships"`
}

// runSBOM writes the bill of materials of an image: the image, its program
// with the Go toolchain and every module with its version and checksum, and
// the base image. The document depends on its inputs only.
func runSBOM(out io.Writer, program, image, digest, base, created string) error {
	if program == "" || image == "" || digest == "" || base == "" || created == "" {
		return errors.New("-program, -image, -digest, -base and -created are needed")
	}
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		return fmt.Errorf("%s: %w", program, err)
	}
	at, err := time.Parse(time.RFC3339, created)
	if err != nil {
		return fmt.Errorf("-created: %w", err)
	}
	document, err := sbom(info, image, digest, base, at)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(document)
}

// sbom makes the bill of materials. A licence is stated as NOASSERTION: the
// program does not record the licences of its modules.
func sbom(info *debug.BuildInfo, image, digest, base string, created time.Time) (spdxDocument, error) {
	var d spdxDocument
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
		return d, fmt.Errorf("-digest: %q is no digest", digest)
	}
	const none = "NOASSERTION"
	d.SPDXVersion, d.DataLicense, d.SPDXID = "SPDX-2.3", "CC0-1.0", "SPDXRef-DOCUMENT"
	d.Name = image + "@" + digest
	d.DocumentNamespace = "https://github.com/brmnl/starshift/spdx/" + image + "/" + digest
	d.CreationInfo.Created = created.UTC().Format(time.RFC3339)
	d.CreationInfo.Creators = []string{"Tool: starshift-imagepipeline", "Organization: The StarShift authors"}
	add := func(p spdxPackage) string {
		p.DownloadLocation, p.LicenseConcluded, p.CopyrightText = none, none, none
		if p.LicenseDeclared == "" {
			p.LicenseDeclared = none
		}
		d.Packages = append(d.Packages, p)
		return p.SPDXID
	}
	hexDigest := strings.TrimPrefix(digest, "sha256:")
	root := add(spdxPackage{
		SPDXID: "SPDXRef-Image", Name: image, VersionInfo: digest, LicenseDeclared: "Apache-2.0",
		Checksums:    []spdxSummary{{Algorithm: "SHA256", Value: hexDigest}},
		ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:oci/" + lastElement(image) + "@" + digest + "?repository_url=" + image}},
	})
	d.Relationships = append(d.Relationships, spdxRelationship{Element: "SPDXRef-DOCUMENT", Type: "DESCRIBES", Related: root})
	contains := func(id string) {
		d.Relationships = append(d.Relationships, spdxRelationship{Element: root, Type: "CONTAINS", Related: id})
	}
	contains(add(spdxPackage{
		SPDXID: "SPDXRef-Base", Name: base, Comment: "The base image of the image, by digest",
		ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:docker/" + base}},
	}))
	contains(add(spdxPackage{
		SPDXID: "SPDXRef-Program", Name: info.Main.Path, VersionInfo: info.Main.Version, LicenseDeclared: "Apache-2.0",
		Comment: "The program /usr/bin/caddy, built with " + info.GoVersion,
	}))
	contains(add(spdxPackage{
		SPDXID: "SPDXRef-Toolchain", Name: "stdlib", VersionInfo: info.GoVersion, Comment: "The standard library of the Go toolchain that built the program",
		ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:golang/stdlib@" + strings.TrimPrefix(info.GoVersion, "go")}},
	}))
	for _, m := range info.Deps {
		if m.Replace != nil {
			return d, fmt.Errorf("the program replaces %s", m.Path)
		}
		sum := sha256.Sum256([]byte(m.Path + "@" + m.Version))
		contains(add(spdxPackage{
			SPDXID: "SPDXRef-Module-" + hex.EncodeToString(sum[:8]), Name: m.Path, VersionInfo: m.Version,
			Comment:      "Go module; checksum " + m.Sum,
			ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:golang/" + m.Path + "@" + m.Version}},
		}))
	}
	return d, nil
}

// lastElement returns the last element of a path of slashes.
func lastElement(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}
