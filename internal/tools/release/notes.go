package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// changelogFile holds the changes of each version.
const changelogFile = "CHANGELOG.md"

// runNotes prints the release notes of a version.
func runNotes(out io.Writer, repo, version string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if version == rehearsalVersion {
		return fmt.Errorf("-version: %s is the version of a rehearsal of the release pipeline, which no release uses", version)
	}
	content, err := os.ReadFile(filepath.Join(repo, changelogFile)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return err
	}
	notes, err := releaseNotes(string(content), version)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, notes)
	return err
}

// releaseNotes returns the release notes of a version: the section
// "## [<version>]" of the changelog without its heading, the path of the
// release workflow and the reference of the tag, which the verification
// commands of DST-008 need, and the state of verification of every platform
// of Tier 1 (DST-040).
func releaseNotes(changelog, version string) (string, error) {
	heading := "## [" + version + "]"
	var section []string
	inside := false
	for line := range strings.Lines(changelog) {
		switch {
		case strings.HasPrefix(line, "## "):
			// The next heading of the same level ends the section.
			inside = !inside && (strings.TrimRight(line, "\n") == heading || strings.HasPrefix(line, heading+" "))
		case inside:
			section = append(section, line)
		}
	}
	body := strings.TrimSpace(strings.Join(section, ""))
	if body == "" {
		return "", fmt.Errorf("%s has no section %q with content: the release notes of the version come from it", changelogFile, heading)
	}
	workflow := repository + "/.github/workflows/release.yml"
	return fmt.Sprintf(`%s

## Verification

The files of this release were built by the workflow %[2]s from the tag reference %[3]s. The verification of a download (DST-008) names both:

%[4]s
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/%[2]s@%[3]s --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing checksums.txt
gh attestation verify starshift_%[5]s_<os>_<arch>.tar.gz --repo %[6]s --signer-workflow %[2]s --source-ref %[3]s
%[4]s

## Platforms

The state of verification of every platform of Tier 1 in this release (DST-019, DST-020). The release was published only after every job of its gate had passed, the tests of the last column among them. A platform that is not verified stays in Tier 1: a defect on it blocks a release. The compatibility matrix of this release is https://github.com/%[6]s/blob/v%[5]s/docs/compatibility.md.

%[7]s`, body, workflow, "refs/tags/v"+version, "```", version, repository, platformTable(tier1())), nil
}
