package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

const (
	// buildTimeout bounds one run of the Go command.
	buildTimeout = 10 * time.Minute
	// gitTimeout bounds one run of git.
	gitTimeout = 30 * time.Second

	// mainPackage is the package of the program.
	mainPackage = "./cmd/starshift"
	// mainModule is the module of the program.
	mainModule = "github.com/brmnl/starshift"
	// binaryName is the name of the binary in an archive.
	binaryName = "starshift"
	// schemaDir holds the schema files of the JSON documents, which a test
	// of internal/cli compares with the code (CLI-024).
	schemaDir = "docs/reference/schemas"
	// checksumFile is the name of the file of checksums (DST-003).
	checksumFile = "checksums.txt"
	// bundleFile is the name of the signature bundle (DST-004), which
	// checksums.txt does not list.
	bundleFile = checksumFile + ".sigstore.json"

	// assetsDir and binariesDir are the folders of the output of dist.
	assetsDir   = "assets"
	binariesDir = "binaries"
)

// platform is a platform of DST-001, in the terms of Go.
type platform struct {
	goos, goarch string
}

func (p platform) String() string { return p.goos + "/" + p.goarch }

// archiveName returns the file name of the archive of a version for the
// platform (DST-002).
func (p platform) archiveName(version string) string {
	return fmt.Sprintf("starshift_%s_%s_%s.tar.gz", version, p.goos, p.goarch)
}

// platforms returns the platforms of DST-001.
func platforms() []platform {
	return []platform{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "arm64"}}
}

// source is the commit from which a release is built.
type source struct {
	revision string
	// time is the commit time, which every file time of an archive and
	// the time of each bill of materials is.
	time time.Time
}

// runDist builds the binaries and writes the files of the release.
func runDist(ctx context.Context, out io.Writer, repo, version, dir, nfpm string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("-out is needed")
	}
	if nfpm == "" {
		return errors.New("-nfpm is needed: the packages of a release are built by nFPM (make nfpm)")
	}
	if version == upgradeVersion {
		return fmt.Errorf("-version: %s is the version from which the package tests upgrade, which is older than every release", version)
	}
	src, err := tagSource(ctx, repo, version)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o750); err != nil { //nolint:gosec // The folder is an argument of the person who runs the command.
		return fmt.Errorf("-out: %w", err)
	}
	assets, binaries, upgrade := filepath.Join(dir, assetsDir), filepath.Join(dir, binariesDir), filepath.Join(dir, upgradeDir)
	for _, d := range []string{assets, binaries, upgrade} {
		if err := os.Mkdir(d, 0o750); err != nil { //nolint:gosec // A folder below the one of the person who runs the command.
			return err
		}
	}
	accepted, err := readAcceptedFile(repo)
	if err != nil {
		return err
	}
	licence, err := os.ReadFile(filepath.Join(repo, "LICENSE")) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return err
	}
	notice, err := os.ReadFile(filepath.Join(repo, "NOTICE")) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return err
	}
	infos := map[platform]*debug.BuildInfo{}
	for _, p := range platforms() {
		binary := filepath.Join(binaries, p.goos+"_"+p.goarch, binaryName)
		if err := build(ctx, repo, p, binary); err != nil {
			return err
		}
		info, err := buildinfo.ReadFile(binary)
		if err != nil {
			return fmt.Errorf("%s: %w", binary, err)
		}
		if problems := checkBuildInfo(info, p, version, src.revision); len(problems) > 0 {
			return fmt.Errorf("the binary for %s does not record the build of the tag:\n  %s", p, strings.Join(problems, "\n  "))
		}
		infos[p] = info
		if _, err := fmt.Fprintf(out, "built %s for %s with %s\n", binary, p, info.GoVersion); err != nil {
			return err
		}
	}
	texts, err := moduleTexts(ctx, repo, infos)
	if err != nil {
		return err
	}
	inputs := map[platform]packageInput{}
	for _, p := range platforms() {
		binary := filepath.Join(binaries, p.goos+"_"+p.goarch, binaryName)
		content, err := os.ReadFile(binary) //nolint:gosec // The path is one that this command wrote.
		if err != nil {
			return err
		}
		notices, err := noticesFile(notice, infos[p], accepted, texts)
		if err != nil {
			return fmt.Errorf("the notices for %s: %w", p, err)
		}
		inputs[p] = packageInput{binary: content, licence: licence, notice: notices}
		archive, err := makeArchive(src.time, []archiveFile{
			{name: binaryName, mode: 0o755, content: content},
			{name: "LICENSE", mode: 0o644, content: licence},
			{name: "NOTICE", mode: 0o644, content: notices},
		})
		if err != nil {
			return err
		}
		name := p.archiveName(version)
		if err := os.WriteFile(filepath.Join(assets, name), archive, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
			return err
		}
		sum := sha256.Sum256(archive)
		document, err := sbom(sbomInput{
			artefact: name, digest: hex.EncodeToString(sum[:]), version: version,
			revision: src.revision, created: src.time, info: infos[p], accepted: accepted,
		})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(assets, name+".spdx.json"), document, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
			return err
		}
	}
	if err := writePackages(ctx, out, nfpm, version, src, infos, accepted, inputs, dir); err != nil {
		return err
	}
	source, err := sourceArchive(ctx, repo, version, src.time)
	if err != nil {
		return fmt.Errorf("the source archive: %w", err)
	}
	if err := os.WriteFile(filepath.Join(assets, sourceArchiveName(version)), source, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
		return err
	}
	if err := copySchemas(repo, assets); err != nil {
		return err
	}
	if err := copyInstallScript(repo, assets); err != nil {
		return err
	}
	sums, err := checksums(assets)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(assets, checksumFile), sums, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
		return err
	}
	_, err = fmt.Fprintf(out, "wrote the files of the release %s of the commit %s into %s:\n%s", version, src.revision, assets, sums)
	return err
}

// writePackages builds the packages of the Linux platforms from the files of
// their archives and the completion scripts of the binary of the build
// machine, with their bills of materials, and the packages with which the
// package tests start an upgrade.
func writePackages(ctx context.Context, out io.Writer, nfpm, version string, src source, infos map[platform]*debug.BuildInfo, accepted map[string]string, inputs map[platform]packageInput, dir string) error {
	host, err := hostBinary(filepath.Join(dir, binariesDir))
	if err != nil {
		return err
	}
	scripts, err := completionScripts(ctx, host)
	if err != nil {
		return err
	}
	for _, p := range packagePlatforms() {
		in := inputs[p]
		in.completions = scripts
		inputs[p] = in
	}
	work := filepath.Join(dir, stagingDir)
	if err := os.Mkdir(work, 0o750); err != nil { //nolint:gosec // A folder below the one of the person who runs the command.
		return err
	}
	assets := filepath.Join(dir, assetsDir)
	if err := buildPackages(ctx, nfpm, version, src.time, inputs, work, assets, filepath.Join(dir, upgradeDir)); err != nil {
		return err
	}
	if err := os.RemoveAll(work); err != nil { //nolint:gosec // The folder that this command made.
		return err
	}
	for _, p := range packagePlatforms() {
		for _, f := range packageFormats() {
			name := f.fileName(version, p)
			content, err := os.ReadFile(filepath.Join(assets, name)) //nolint:gosec // The path is one that this command wrote.
			if err != nil {
				return err
			}
			sum := sha256.Sum256(content)
			document, err := sbom(sbomInput{
				artefact: name, digest: hex.EncodeToString(sum[:]), kind: f.kind(), version: version,
				revision: src.revision, created: src.time, info: infos[p], accepted: accepted,
			})
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(assets, name+".spdx.json"), document, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
				return err
			}
			if _, err := fmt.Fprintf(out, "built %s with nFPM\n", name); err != nil {
				return err
			}
		}
	}
	return nil
}

// tagSource returns the commit of the tag v<version> and its time. The tag
// names the commit of the working tree, and the working tree is clean, so
// that the Go command records the version of the tag, the commit and its
// time in the binaries (F-429).
func tagSource(ctx context.Context, repo, version string) (source, error) {
	head, err := git(ctx, repo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return source{}, err
	}
	tagged, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/tags/v"+version+"^{commit}")
	if err != nil {
		return source{}, fmt.Errorf("the tag v%s does not exist: %w", version, err)
	}
	if tagged != head {
		return source{}, fmt.Errorf("the tag v%s names the commit %s, and the working tree is at %s", version, tagged, head)
	}
	status, err := git(ctx, repo, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return source{}, err
	}
	if status != "" {
		return source{}, fmt.Errorf("the working tree differs from the commit of the tag, so the Go command would not record the version of the tag:\n%s", status)
	}
	stamp, err := git(ctx, repo, "show", "--no-patch", "--format=%cI", "HEAD")
	if err != nil {
		return source{}, err
	}
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return source{}, fmt.Errorf("the commit time %q: %w", stamp, err)
	}
	return source{revision: head, time: at.UTC()}, nil
}

// build builds the program for a platform. The environment is explicit,
// so that no variable of the machine changes the binary: no cgo, the
// baseline of each architecture, no path of the machine (-trimpath), and
// the version, commit and commit time of the tag from the working tree
// (-buildvcs=true), which internal/version reports.
func build(ctx context.Context, repo string, p platform, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=true", "-o", binary, "--", mainPackage) //nolint:gosec // The output path is a folder of the person who runs the command.
	cmd.Dir = repo
	cmd.Env = append(goEnvironment(),
		"GOOS="+p.goos, "GOARCH="+p.goarch, "CGO_ENABLED=0",
		"GOAMD64=v1", "GOARM64=v8.0", "GOFLAGS=-mod=readonly")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build for %s: %w: %s", p, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// goEnvironment returns the variables of the environment that the Go
// command needs to find itself, its caches and the module proxy, and no
// variable that changes what it builds.
func goEnvironment() []string {
	var env []string
	for _, name := range []string{"PATH", "HOME", "XDG_CACHE_HOME", "TMPDIR", "GOCACHE", "GOMODCACHE", "GOPATH", "GOROOT", "GOPROXY", "GOSUMDB", "GOTOOLCHAIN"} {
		if value, found := os.LookupEnv(name); found {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// checkBuildInfo returns how the build information of a binary differs from
// that of a build of the tag v<version> at the revision for the platform.
func checkBuildInfo(info *debug.BuildInfo, p platform, version, revision string) []string {
	var problems []string
	if info.Path != mainModule+"/cmd/starshift" || info.Main.Path != mainModule {
		problems = append(problems, fmt.Sprintf("the program is %s of the module %s", info.Path, info.Main.Path))
	}
	if info.Main.Version != "v"+version {
		problems = append(problems, fmt.Sprintf("the version is %q, not v%s", info.Main.Version, version))
	}
	want := map[string]string{
		"vcs": "git", "vcs.revision": revision, "vcs.modified": "false",
		"-trimpath": "true", "CGO_ENABLED": "0", "GOOS": p.goos, "GOARCH": p.goarch,
	}
	got := map[string]string{}
	for _, s := range info.Settings {
		got[s.Key] = s.Value
	}
	for _, key := range sortedKeys(want) {
		if got[key] != want[key] {
			problems = append(problems, fmt.Sprintf("the build setting %s is %q, not %q", key, got[key], want[key]))
		}
	}
	for _, m := range info.Deps {
		if m.Replace != nil {
			problems = append(problems, fmt.Sprintf("the module %s is replaced by %s %s", m.Path, m.Replace.Path, m.Replace.Version))
		}
		if m.Sum == "" {
			problems = append(problems, fmt.Sprintf("the module %s %s has no checksum", m.Path, m.Version))
		}
	}
	return problems
}

// copySchemas copies the schema files of the JSON documents into the
// folder of the release (DST-002, CLI-024).
func copySchemas(repo, assets string) error {
	tree := os.DirFS(filepath.Join(repo, schemaDir))
	names, err := fs.Glob(tree, "*.schema.json")
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no schema file in %s", schemaDir)
	}
	for _, name := range names {
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(assets, name), content, 0o644); err != nil { //nolint:gosec // A release file is readable by everyone.
			return err
		}
	}
	return nil
}

// copyInstallScript copies the install script of the repository into the
// folder of the release unchanged (DST-045).
func copyInstallScript(repo, assets string) error {
	content, err := os.ReadFile(filepath.Join(repo, installScript)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(assets, installScript), content, 0o644) //nolint:gosec // A release file is readable by everyone.
}

// checksums returns the content of checksums.txt for the files of a
// folder: one line for each file, in the order of the names, in the form
// that sha256sum writes (DST-003). The file itself and the signature bundle
// are not listed.
func checksums(dir string) ([]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, entry := range entries {
		name := entry.Name()
		if name == checksumFile || name == bundleFile {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("%s is no regular file", name)
		}
		content, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // The name is one of the folder that this command wrote.
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(content)
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	return b.Bytes(), nil
}

// git runs one git command in the repository and returns its output
// without the final line break. The command gets no variable of the
// environment that starts with "GIT_", which would point it at another
// repository.
func git(ctx context.Context, repo string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...) //nolint:gosec // The arguments are fixed, except a version that was checked.
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(output), "\n"), nil
}

// sortedKeys returns the keys of a map in ascending order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
