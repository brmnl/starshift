package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strings"
	"time"
)

// spdxPackage is a package of a bill of materials in the format SPDX 2.3.
type spdxPackage struct {
	SPDXID           string         `json:"SPDXID"`
	Name             string         `json:"name"`
	VersionInfo      string         `json:"versionInfo,omitempty"`
	PackageFileName  string         `json:"packageFileName,omitempty"`
	DownloadLocation string         `json:"downloadLocation"`
	FilesAnalyzed    bool           `json:"filesAnalyzed"`
	LicenseConcluded string         `json:"licenseConcluded"`
	LicenseDeclared  string         `json:"licenseDeclared"`
	CopyrightText    string         `json:"copyrightText"`
	Comment          string         `json:"comment,omitempty"`
	ExternalRefs     []spdxRef      `json:"externalRefs,omitempty"`
	Checksums        []spdxChecksum `json:"checksums,omitempty"`
}

type spdxRef struct {
	Category string `json:"referenceCategory"`
	Type     string `json:"referenceType"`
	Locator  string `json:"referenceLocator"`
}

type spdxChecksum struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"checksumValue"`
}

type spdxRelationship struct {
	Element string `json:"spdxElementId"`
	Type    string `json:"relationshipType"`
	Related string `json:"relatedSpdxElement"`
}

type spdxCreationInfo struct {
	Created  string   `json:"created"`
	Creators []string `json:"creators"`
}

type spdxDocument struct {
	SPDXVersion       string             `json:"spdxVersion"`
	DataLicense       string             `json:"dataLicense"`
	SPDXID            string             `json:"SPDXID"`
	Name              string             `json:"name"`
	DocumentNamespace string             `json:"documentNamespace"`
	CreationInfo      spdxCreationInfo   `json:"creationInfo"`
	Packages          []spdxPackage      `json:"packages"`
	Relationships     []spdxRelationship `json:"relationships"`
}

const (
	// spdxNone is the value of a field about which the document makes no
	// statement.
	spdxNone = "NOASSERTION"
	// programID and toolchainID name the program and the Go toolchain in a
	// bill of materials.
	programID   = "SPDXRef-Program"
	toolchainID = "SPDXRef-Toolchain"
)

// sbomInput is what the bill of materials of an archive or a package
// states.
type sbomInput struct {
	// artefact is the file name of the archive or package, and digest
	// its SHA-256 checksum in hexadecimal.
	artefact, digest string
	// kind describes the artefact: "The release archive" when empty.
	kind     string
	version  string
	revision string
	// created is the commit time of the tag, so that the document depends
	// on the source only.
	created  time.Time
	info     *debug.BuildInfo
	accepted map[string]string
}

// sbom returns the bill of materials of an archive in the format SPDX 2.3,
// in JSON (DST-005): the archive, the program in it with its version and
// commit, the Go toolchain that built it, and every module that the binary
// holds, with its version, its licence from the list of accepted modules
// and its checksum.
func sbom(in sbomInput) ([]byte, error) {
	d := spdxDocument{
		SPDXVersion: "SPDX-2.3", DataLicense: "CC0-1.0", SPDXID: "SPDXRef-DOCUMENT",
		Name:              in.artefact,
		DocumentNamespace: "https://github.com/" + repository + "/releases/download/v" + in.version + "/" + in.artefact + ".spdx.json#sha256-" + in.digest,
		CreationInfo: spdxCreationInfo{
			Created:  in.created.UTC().Format(time.RFC3339),
			Creators: []string{"Organization: The StarShift authors", "Tool: starshift-release-" + in.version},
		},
	}
	add := func(p spdxPackage) string {
		p.DownloadLocation, p.LicenseConcluded, p.CopyrightText = spdxNone, spdxNone, spdxNone
		if p.LicenseDeclared == "" {
			p.LicenseDeclared = spdxNone
		}
		d.Packages = append(d.Packages, p)
		return p.SPDXID
	}
	id, kind, holder := "SPDXRef-Archive", "The release archive", "archive"
	if in.kind != "" {
		id, kind, holder = "SPDXRef-Package", in.kind, "package"
	}
	archive := add(spdxPackage{
		SPDXID: id, Name: in.artefact, VersionInfo: in.version, PackageFileName: in.artefact,
		LicenseDeclared: "Apache-2.0", Comment: kind,
		Checksums: []spdxChecksum{{Algorithm: "SHA256", Value: in.digest}},
	})
	d.Relationships = append(d.Relationships, spdxRelationship{Element: "SPDXRef-DOCUMENT", Type: "DESCRIBES", Related: archive})
	program := add(spdxPackage{
		SPDXID: programID, Name: in.info.Main.Path, VersionInfo: in.info.Main.Version, LicenseDeclared: "Apache-2.0",
		Comment:      "The program starshift of the " + holder + ", built from the commit " + in.revision + " with " + in.info.GoVersion,
		ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:golang/" + in.info.Main.Path + "@" + in.info.Main.Version}},
	})
	d.Relationships = append(d.Relationships, spdxRelationship{Element: archive, Type: "CONTAINS", Related: program})
	contains := func(id string) {
		d.Relationships = append(d.Relationships, spdxRelationship{Element: program, Type: "CONTAINS", Related: id})
	}
	contains(add(spdxPackage{
		SPDXID: toolchainID, Name: "stdlib", VersionInfo: in.info.GoVersion, LicenseDeclared: toolchainLicence,
		Comment:      "The standard library and the runtime of the Go toolchain that built the program",
		ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:golang/stdlib@" + strings.TrimPrefix(in.info.GoVersion, "go")}},
	}))
	for _, m := range in.info.Deps {
		licence, found := in.accepted[m.Path]
		if !found {
			return nil, fmt.Errorf("the module %s is not in %s", m.Path, acceptedFile)
		}
		sum := sha256.Sum256([]byte(moduleKey(m.Path, m.Version)))
		contains(add(spdxPackage{
			SPDXID: "SPDXRef-Module-" + hex.EncodeToString(sum[:8]), Name: m.Path, VersionInfo: m.Version,
			LicenseDeclared: licence, Comment: "Go module; checksum " + m.Sum,
			ExternalRefs: []spdxRef{{Category: "PACKAGE-MANAGER", Type: "purl", Locator: "pkg:golang/" + m.Path + "@" + m.Version}},
		}))
	}
	content, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(content, '\n'), nil
}

// sbomModules returns the modules that a bill of materials states in the
// program, each as "<path> <version>", and the version of the toolchain.
func sbomModules(content []byte) (modules []string, toolchain string, err error) {
	var d spdxDocument
	if err := json.Unmarshal(content, &d); err != nil {
		return nil, "", err
	}
	if d.SPDXVersion != "SPDX-2.3" {
		return nil, "", fmt.Errorf("the document has the version %q, not SPDX-2.3", d.SPDXVersion)
	}
	names := map[string]spdxPackage{}
	for _, p := range d.Packages {
		names[p.SPDXID] = p
	}
	for _, r := range d.Relationships {
		if r.Element != programID || r.Type != "CONTAINS" {
			continue
		}
		p, found := names[r.Related]
		switch {
		case !found:
			return nil, "", fmt.Errorf("the relationship names %s, which is no package", r.Related)
		case p.SPDXID == toolchainID:
			toolchain = p.VersionInfo
		default:
			if p.LicenseDeclared == "" || p.LicenseDeclared == spdxNone {
				return nil, "", fmt.Errorf("the module %s has no licence", p.Name)
			}
			modules = append(modules, p.Name+" "+p.VersionInfo)
		}
	}
	return modules, toolchain, nil
}
