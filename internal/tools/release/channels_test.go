package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// channelRelease writes the archives of the platforms of DST-001 and a
// checksums.txt that lists them into a new folder.
func channelRelease(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, p := range platforms() {
		name := p.archiveName(version)
		content := []byte("archive of " + p.String())
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
		sum := sha256.Sum256(content)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	if err := os.WriteFile(filepath.Join(dir, checksumFile), []byte(sums.String()), 0o600); err != nil {
		t.Fatalf("write checksums.txt: got error %v, want none", err)
	}
	return dir
}

// fileSum returns the SHA-256 checksum of a file in hexadecimal.
func fileSum(t *testing.T, file string) string {
	t.Helper()
	content, err := os.ReadFile(file) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", file, err)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// The formula names the archive of macOS arm64 of the release with its
// checksum from checksums.txt and the version, installs the binary, the
// licence texts and the completion scripts, tests the version, and holds
// no step that changes an extended attribute, a signature or a security
// setting.
//
// Spec: DST-041
func TestFormula(t *testing.T) {
	const version = "1.4.2"
	dir := channelRelease(t, version)
	archive := "starshift_1.4.2_darwin_arm64.tar.gz"
	var out bytes.Buffer
	if err := runFormula(&out, version, dir, releasesBase); err != nil {
		t.Fatalf("runFormula: got error %v, want none", err)
	}
	formula := out.String()
	for _, want := range []string{
		`url "https://github.com/brmnl/starshift/releases/download/v1.4.2/` + archive + `"`,
		`sha256 "` + fileSum(t, filepath.Join(dir, archive)) + `"`,
		`version "1.4.2"`,
		`license "Apache-2.0"`,
		`bin.install "starshift"`,
		`prefix.install "LICENSE", "NOTICE"`,
		`(bash_completion/"starshift").write Utils.safe_popen_read(bin/"starshift", "completion", "bash")`,
		`(zsh_completion/"_starshift").write Utils.safe_popen_read(bin/"starshift", "completion", "zsh")`,
		`(fish_completion/"starshift.fish").write Utils.safe_popen_read(bin/"starshift", "completion", "fish")`,
		`assert_equal "1.4.2", shell_output("#{bin}/starshift version --short").strip`,
	} {
		if !strings.Contains(formula, want) {
			t.Errorf("formula: got\n%s\nwant a line with %s", formula, want)
		}
	}
	// DST-041-3: no step that removes or changes an extended attribute, a
	// signature or a security setting.
	if found := regexp.MustCompile(`(?i)xattr|quarantine|codesign|spctl|csrutil|gatekeeper`).FindString(formula); found != "" {
		t.Errorf("formula: got %q, want no step on an extended attribute, a signature or a security setting", found)
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		file := filepath.Join(t.TempDir(), "starshift.rb")
		if err := os.WriteFile(file, out.Bytes(), 0o600); err != nil {
			t.Fatalf("write the formula: got error %v, want none", err)
		}
		if output, err := exec.CommandContext(t.Context(), ruby, "-c", file).CombinedOutput(); err != nil { //nolint:gosec // The program and the file of the test.
			t.Errorf("ruby -c: got error %v and output %s, want none", err, output)
		}
	}

	// The test of the formula takes the files of the run from a folder.
	out.Reset()
	if err := runFormula(&out, version, dir, "file:///tmp/site"); err != nil {
		t.Fatalf("runFormula with a folder: got error %v, want none", err)
	}
	if want := `url "file:///tmp/site/releases/download/v1.4.2/` + archive + `"`; !strings.Contains(out.String(), want) {
		t.Errorf("formula with a folder: got\n%s\nwant a line with %s", out.String(), want)
	}
}

// The files of the channels are refused for a pre-release, for an archive
// that checksums.txt does not list or lists with another checksum, and
// the formula for an address that it does not take.
//
// Spec: DST-010, DST-012, DST-041
func TestChannels_Refused(t *testing.T) {
	const version = "1.4.2"
	darwin := platform{"darwin", "arm64"}.archiveName(version)
	amd64 := platform{"linux", "amd64"}.archiveName(version)
	tests := []struct {
		name    string
		version string
		change  func(t *testing.T, dir string)
		base    string
		want    string
	}{
		{name: "pre_release", version: "1.5.0-rc.1", want: "1.5.0-rc.1 is a pre-release, which goes to neither the Homebrew tap nor the Arch User Repository"},
		{name: "no_version", version: "v1.4.2", want: "is no version of a release"},
		{
			name: "not_listed", version: version,
			change: func(t *testing.T, dir string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, checksumFile), "", 0o600)
			},
			want: "checksums.txt has no line for starshift_1.4.2_",
		},
		{
			name: "another_checksum", version: version,
			change: func(t *testing.T, dir string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, darwin), "changed", 0o600)
				writeFile(t, filepath.Join(dir, amd64), "changed", 0o600)
			},
			want: "has another checksum than checksums.txt lists",
		},
		{name: "plain_http", version: version, base: "http://127.0.0.1:8080", want: "is no address with https:// or file://"},
		{name: "quote", version: version, base: `https://example.com/a"b`, want: "is no address with https:// or file://"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := channelRelease(t, version)
			if tt.change != nil {
				tt.change(t, dir)
			}
			base := releasesBase
			if tt.base != "" {
				base = tt.base
			}
			var out bytes.Buffer
			if err := runFormula(&out, tt.version, dir, base); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("runFormula: got error %v, want one that contains %q", err, tt.want)
			}
			if tt.base != "" {
				return
			}
			target := filepath.Join(t.TempDir(), "aur")
			if err := runAUR(&out, tt.version, dir, target); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("runAUR: got error %v, want one that contains %q", err, tt.want)
			}
			if _, err := os.Stat(target); err == nil {
				t.Errorf("runAUR: got the folder %s, want none after a refusal", target)
			}
		})
	}
}

// The PKGBUILD of starshift-bin names the archives of the two Linux
// platforms with their checksums from checksums.txt, installs the paths of
// DST-012 and keeps the binary unchanged; Bash reads from it the values
// that the .SRCINFO states, in its order.
//
// Spec: DST-012
func TestAUR(t *testing.T) {
	const version = "1.4.2"
	dir := channelRelease(t, version)
	target := filepath.Join(t.TempDir(), "aur")
	var out bytes.Buffer
	if err := runAUR(&out, version, dir, target); err != nil {
		t.Fatalf("runAUR: got error %v, want none", err)
	}
	pkgbuild, err := os.ReadFile(filepath.Join(target, "PKGBUILD")) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("read PKGBUILD: got error %v, want none", err)
	}
	srcinfoText, err := os.ReadFile(filepath.Join(target, ".SRCINFO")) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("read .SRCINFO: got error %v, want none", err)
	}
	amd64, arm64 := "starshift_1.4.2_linux_amd64.tar.gz", "starshift_1.4.2_linux_arm64.tar.gz"
	for _, want := range []string{
		"pkgname=starshift-bin\n",
		"pkgver=1.4.2\n",
		"depends=('openssh')\n",
		"options=('!strip' '!debug')\n",
		"source_x86_64=('https://github.com/brmnl/starshift/releases/download/v1.4.2/" + amd64 + "')\n",
		"source_aarch64=('https://github.com/brmnl/starshift/releases/download/v1.4.2/" + arm64 + "')\n",
		"sha256sums_x86_64=('" + fileSum(t, filepath.Join(dir, amd64)) + "')\n",
		"sha256sums_aarch64=('" + fileSum(t, filepath.Join(dir, arm64)) + "')\n",
		`install -Dm755 starshift "$pkgdir/usr/bin/starshift"`,
		`install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"`,
		`install -Dm644 starshift.bash "$pkgdir/usr/share/bash-completion/completions/starshift"`,
		`install -Dm644 _starshift "$pkgdir/usr/share/zsh/site-functions/_starshift"`,
		`install -Dm644 starshift.fish "$pkgdir/usr/share/fish/vendor_completions.d/starshift.fish"`,
	} {
		if !strings.Contains(string(pkgbuild), want) {
			t.Errorf("PKGBUILD: got\n%s\nwant a line with %s", pkgbuild, want)
		}
	}
	if !strings.HasPrefix(string(srcinfoText), "pkgbase = starshift-bin\n\tpkgdesc = ") || !strings.HasSuffix(string(srcinfoText), "\n\npkgname = starshift-bin\n") {
		t.Errorf(".SRCINFO: got\n%s\nwant the section pkgbase and the section pkgname", srcinfoText)
	}
	if !strings.Contains(out.String(), "wrote PKGBUILD and .SRCINFO of starshift-bin 1.4.2") {
		t.Errorf("output: got %q, want the files named", out.String())
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	// The fields of the section pkgbase as Bash reads them from the
	// PKGBUILD, in the order of the .SRCINFO.
	const script = `set -eu
. "$1"
one() { printf '\t%s = %s\n' "$1" "$2"; }
all() { local key=$1; shift; local v; for v in "$@"; do one "$key" "$v"; done; }
printf 'pkgbase = %s\n' "$pkgname"
one pkgdesc "$pkgdesc"; one pkgver "$pkgver"; one pkgrel "$pkgrel"; one url "$url"
all arch "${arch[@]}"; all license "${license[@]}"; all depends "${depends[@]}"
all optdepends "${optdepends[@]}"; all provides "${provides[@]}"; all conflicts "${conflicts[@]}"
all options "${options[@]}"
all source_x86_64 "${source_x86_64[@]}"; all sha256sums_x86_64 "${sha256sums_x86_64[@]}"
all source_aarch64 "${source_aarch64[@]}"; all sha256sums_aarch64 "${sha256sums_aarch64[@]}"
printf '\npkgname = %s\n' "$pkgname"
`
	got, err := exec.CommandContext(t.Context(), bash, "-c", script, "bash", filepath.Join(target, "PKGBUILD")).Output() //nolint:gosec // A fixed script on the file of the test.
	if err != nil {
		t.Fatalf("bash reads the PKGBUILD: got error %v, want none", err)
	}
	if string(got) != string(srcinfoText) {
		t.Errorf(".SRCINFO: got\n%s\nwant what Bash reads from the PKGBUILD\n%s", srcinfoText, got)
	}
}
