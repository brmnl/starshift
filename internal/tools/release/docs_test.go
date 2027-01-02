package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/ingress/line"
)

// The tests of this file read the documentation of a release: the
// installation (docs/install.md), the page on WSL2 (docs/wsl2.md) and the
// compatibility matrix (docs/compatibility.md).

// The documents of a release that the tests read.
const (
	installDocument       = "docs/install.md"
	wslDocument           = "docs/wsl2.md"
	compatibilityDocument = "docs/compatibility.md"
)

// The documented commands of DST-008 and DST-045.
const (
	verifySignature = "cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version> --certificate-oidc-issuer https://token.actions.githubusercontent.com"
	verifyChecksum  = "sha256sum --check --ignore-missing checksums.txt"
	installCommand  = `sh -c "$(curl -fsSL https://github.com/brmnl/starshift/releases/latest/download/install.sh)"`
)

// codeLines returns the lines of the fenced code blocks of a Markdown
// text, each with its offset in the text.
func codeLines(text string) map[int]string {
	lines := map[int]string{}
	inside := false
	offset := 0
	for l := range strings.Lines(text) {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			inside = !inside
		case inside:
			lines[offset] = trimmed
		}
		offset += len(l)
	}
	return lines
}

// flat returns a text with every run of white space replaced by one space.
func flat(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// toShell matches a command that passes a downloaded script to a shell.
var toShell = regexp.MustCompile(`(curl|wget)\b[^|]*\|\s*(sudo\s+)?(ba|da|z)?sh\b|\b(ba|da|z)?sh\s+(-c\s+"?\$\(|<\()\s*(curl|wget)`)

// The installation documentation passes no downloaded script to a shell
// but the install script, and presents the install script only after the
// steps of the verified download (case DST-008-2).
//
// Spec: DST-008, DST-045
func TestInstallDocumentation_PassesOnlyTheInstallScriptToAShell(t *testing.T) {
	text := readRepositoryFile(t, installDocument)
	step4 := strings.Index(text, "4. Unpack the archive")
	if step4 < 0 {
		t.Fatalf("%s: got no step 4 of the verified download", installDocument)
	}
	found := false
	for offset, l := range codeLines(text) {
		if strings.Contains(l, "install.sh") && offset < step4 {
			t.Errorf("%s: got %q before the steps of the verified download, want the install script after them", installDocument, l)
		}
		if !toShell.MatchString(l) {
			continue
		}
		if !strings.HasPrefix(l, installCommand) {
			t.Errorf("%s: got %q, which passes a downloaded script to a shell; want only the install script", installDocument, l)
		}
		found = true
	}
	if !found {
		t.Errorf("%s: got no command of the install script, want %q", installDocument, installCommand)
	}
	for _, l := range []string{`sh -c "$(curl -fsSL https://example.org/x.sh)"`, "curl -fsSL https://example.org/x.sh | sudo bash", "bash <(curl -fsSL https://example.org/x.sh)"} {
		if !toShell.MatchString(l) {
			t.Errorf("toShell: got no match for %q, want one", l)
		}
	}
}

// Every command gh attestation verify of the installation documentation
// carries --signer-workflow with the release workflow and --source-ref
// with the tag of the version (case DST-008-3).
//
// Spec: DST-008
func TestInstallDocumentation_AttestationsNameTheWorkflowAndTheTag(t *testing.T) {
	count := 0
	for _, l := range codeLines(readRepositoryFile(t, installDocument)) {
		if !strings.Contains(l, "gh attestation verify") {
			continue
		}
		count++
		for _, want := range []string{" --repo brmnl/starshift ", " --signer-workflow brmnl/starshift/.github/workflows/release.yml ", " --source-ref refs/tags/v<version>"} {
			if !strings.Contains(l+" ", want) {
				t.Errorf("%s: got %q, want it to contain %q", installDocument, l, strings.TrimSpace(want))
			}
		}
	}
	if count == 0 {
		t.Errorf("%s: got no command gh attestation verify, want the alternative to steps 2 and 3", installDocument)
	}
}

// No document of the installation names a command that removes an
// extended attribute, switches off Gatekeeper or skips a check of a
// signature or of a package manager (case DST-008-4).
//
// Spec: DST-008, DST-041
func TestInstallDocumentation_WeakensNoSecurityMechanism(t *testing.T) {
	forbidden := []string{
		"xattr -d", "xattr -c", "xattr -r", "com.apple.quarantine", "spctl --master-disable", "spctl --global-disable", "spctl --add", "spctl --remove",
		"--nogpgcheck", "--nosignature", "--nodigest", "_pkgverify_level", "--allow-unauthenticated", "trusted=yes", "--force-bad-verify",
		"--insecure", "curl -k ", "--no-check-certificate", "homebrew_no_require_tap_trust", "--no-verify", "--skip-verify",
	}
	for _, name := range []string{installDocument, wslDocument, compatibilityDocument} {
		text := strings.ToLower(readRepositoryFile(t, name))
		for _, command := range forbidden {
			if strings.Contains(text, command) {
				t.Errorf("%s: got %q, want no step that weakens a security mechanism", name, command)
			}
		}
	}
}

// The installation documentation states for macOS that the binary is not
// notarised, that Gatekeeper stops the first start of a binary downloaded
// through a browser, and which ways are supported (case DST-008-6).
//
// Spec: DST-008
func TestInstallDocumentation_StatesGatekeeperForMacOS(t *testing.T) {
	text := flat(readRepositoryFile(t, installDocument))
	for _, want := range []string{
		"The macOS binary carries no Developer ID signature and is not notarised.",
		"Gatekeeper therefore stops the first start of a binary that was downloaded through a browser.",
		"The supported ways on macOS are the steps above, with the download made by `curl`, and Homebrew",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%s: want it to contain %q", installDocument, want)
		}
	}
}

// The installation documentation presents the methods in the order of
// their priority, the verified download with the steps and commands of
// DST-008 first, the packages after verification, and the RPM packages
// installed with dnf (DST-010, DST-013, DST-042).
//
// Spec: DST-008, DST-010, DST-013, DST-042, DST-045
func TestInstallDocumentation_PresentsTheMethodsInTheirOrder(t *testing.T) {
	text := readRepositoryFile(t, installDocument)
	last := -1
	for _, want := range []string{
		"## Verified download of the release archive",
		"1. Download the archive for the platform, `checksums.txt` and `checksums.txt.sigstore.json`",
		"2. Verify the signature of the checksum file",
		verifySignature,
		"3. Verify the archive against the checksum file",
		verifyChecksum,
		"4. Unpack the archive and place the binary `starshift` in a folder on the `PATH`",
		"## The install script",
		installCommand,
		"## Homebrew on macOS",
		"brew install brmnl/tap/starshift",
		"## Arch User Repository",
		"https://aur.archlinux.org/starshift-bin.git",
		"## Debian and Ubuntu packages",
		verifyChecksum,
		"sudo apt install ./starshift_<version>_<arch>.deb",
		"## RPM packages",
		verifyChecksum,
		"sudo dnf install ./starshift-<version>-1.<arch>.rpm",
		"## Building from the source archive",
	} {
		at := strings.Index(text[last+1:], want)
		if at < 0 {
			t.Fatalf("%s: got no %q after offset %d, want the methods of DST-010 in their order", installDocument, want, last+1)
		}
		last += 1 + at
	}
	for _, l := range codeLines(text) {
		if fields := strings.Fields(l); len(fields) > 1 && (fields[0] == "rpm" || fields[0] == "sudo" && fields[1] == "rpm") {
			t.Errorf("%s: got %q, want the RPM packages installed with dnf", installDocument, l)
		}
	}
}

// The page on WSL2 names the Linux binary as the way to use starshift on
// Windows, says that WSL2 is no build target and has no tests of its own,
// and states the refusal of a secret file on the Windows drive (case
// DST-020-7).
//
// Spec: DST-020
func TestWSLDocumentation_StatesTheWayAndItsLimits(t *testing.T) {
	text := flat(readRepositoryFile(t, wslDocument))
	for _, want := range []string{
		"On Windows, use the Linux binary in a Linux distribution of WSL2.",
		"WSL2 is no build target of the project and has no tests of its own.",
		"refused with `secret.file_permissions`",
		"No binary of `starshift` for Windows is published",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%s: want it to contain %q", wslDocument, want)
		}
	}
	if install := readRepositoryFile(t, installDocument); !strings.Contains(install, "(wsl2.md)") {
		t.Errorf("%s: want a link to %s", installDocument, wslDocument)
	}
}

// The compatibility matrix gives every platform of Tier 1 the state of the
// release notes, names the version of macOS that is tested and that
// deployments are verified on Linux only, refers Windows to WSL2, and
// names the format versions, the schemas and the ingress image that the
// source holds (cases DST-019-8, DST-020-8, DST-022-3).
//
// Spec: DST-019, DST-020, DST-022
func TestCompatibilityMatrix_StatesWhatTheReleaseHolds(t *testing.T) {
	text := readRepositoryFile(t, compatibilityDocument)
	if table := platformTable(tier1()); !strings.Contains(text, table) {
		t.Errorf("%s: want the table of the platforms of the release notes:\n%s", compatibilityDocument, table)
	}
	flatText := flat(text)
	for _, want := range []string{
		"The macOS binary is tested on macOS ",
		"Deployment, build and delivery through the local registry are verified on Linux only.",
		"Use the Linux binary in WSL2, as [wsl2.md](wsl2.md) describes.",
		"| Configuration format | Version " + strconv.Itoa(config.FormatVersion) + " |",
		"The repository `" + line.Repository + "`, line " + strconv.Itoa(line.Current) + ", and Caddy " + line.MinimumCaddy + " or later",
	} {
		if !strings.Contains(flatText, want) {
			t.Errorf("%s: want it to contain %q", compatibilityDocument, want)
		}
	}
	if !regexp.MustCompile(`tested on macOS [0-9]+ on arm64`).MatchString(flatText) {
		t.Errorf("%s: want the version of macOS that is tested", compatibilityDocument)
	}
	schemas, err := filepath.Glob(filepath.Join(repositoryRoot, "docs", "reference", "schemas", "*.schema.json"))
	if err != nil || len(schemas) == 0 {
		t.Fatalf("schema files: got %d and error %v, want some", len(schemas), err)
	}
	for _, path := range schemas {
		name := strings.TrimSuffix(filepath.Base(path), ".schema.json")
		if strings.HasPrefix(name, "config-v") {
			continue
		}
		at := strings.LastIndex(name, "-v")
		if at < 0 {
			t.Fatalf("schema file %s: got no version in the name", path)
		}
		if schema := "`" + name[:at] + "/" + name[at+1:] + "`"; !strings.Contains(text, schema) {
			t.Errorf("%s: got no schema %s, want every schema of docs/reference/schemas", compatibilityDocument, schema)
		}
	}
	if _, err := os.Stat(filepath.Join(repositoryRoot, filepath.FromSlash(wslDocument))); err != nil {
		t.Errorf("%s: got error %v, want the page on WSL2", wslDocument, err)
	}
}
