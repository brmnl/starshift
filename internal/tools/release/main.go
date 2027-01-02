// Command release makes and checks the artefacts of a release of starshift
// for the release workflow .github/workflows/release.yml
// (docs/spec/17-distribution-and-compatibility.md, DST-001 to DST-007,
// DST-010, DST-012, DST-013, DST-033, DST-041, DST-042 and DST-045).
//
//	release dist -version <version> -out DIR -nfpm FILE [-repo DIR]
//	release check -version <version> -dir DIR [-repo DIR]
//	release starttime -binary FILE [-runs 20] [-limit 50ms]
//	release notes -version <version> [-repo DIR]
//	release serve -version <version> -dir DIR [-addr 127.0.0.1:0] [-limit 30m]
//	release formula -version <version> -dir DIR [-base-url URL]
//	release aur -version <version> -dir DIR -out DIR
//
// "dist" builds the binaries of the platforms of DST-001 from the commit of
// the tag v<version>, which is the commit of the clean working tree of the
// repository, and writes the files of the release into DIR/assets: one
// archive for each platform with the binary, LICENSE and NOTICE, a Debian
// and an RPM package for each Linux platform, built by the program nFPM
// from the files of the archive and the completion scripts of the binary
// (DST-013, DST-042), one bill of materials for each archive and package,
// the source archive with the source of the commit and the modules of "go
// mod vendor" (DST-002), the schema files of the JSON documents, the install script install.sh of
// the repository (DST-045), and checksums.txt. The binaries
// stay in DIR/binaries, and DIR/upgrade holds the packages of the version
// 0.0.0-0, with which the package tests start an upgrade. The files depend
// only on the source at the tag, on the version of the Go toolchain and on
// the version of nFPM: two runs on two machines give the same bytes
// (DST-007).
//
// "check" checks the files of DIR/assets against DST-001 to DST-005,
// DST-013, DST-033, DST-042 and DST-045: the set of files, the install script, the source archive, the checksums, the content
// of each archive, the size and the linked libraries of each binary, the
// version that it records, and its bill of materials and its notices
// against the modules that the binary records; and the content, the fields
// and the bill of materials of each package, whose files are those of the
// archive of its architecture and the completion scripts that the binary of
// the machine that runs the check writes.
//
// "starttime" starts "starshift version" once without counting it and then
// RUNS times, and fails when the median of the counted starts exceeds LIMIT
// (DST-001).
//
// "serve" serves the files of a release in DIR on a loopback address as
// GitHub serves the releases of the repository, with the release as the
// latest one, and prints the base address that install.sh takes with
// --base-url. The release pipeline tests the install script against it
// (DST-045). It ends on SIGINT or SIGTERM, or after LIMIT.
//
// "formula" prints the formula of the Homebrew tap for the release in DIR
// (DST-041), and "aur" writes PKGBUILD and .SRCINFO of the package
// starshift-bin of the Arch User Repository into a new folder (DST-012).
// Each takes the checksums of the archives from checksums.txt in DIR,
// checks the archives against it, and refuses a pre-release, which these
// channels never take (DST-010).
//
// "notes" prints the release notes of a version: its section of
// CHANGELOG.md and the values that the verification of DST-008 needs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"
)

// repository is the source repository of starshift on GitHub.
const repository = "brmnl/starshift"

// rehearsalVersion is the version under which a rehearsal of the release
// pipeline builds and tests the files of a commit (DST-009). No release
// uses it: dist and check accept it, and notes, which only a release
// runs, refuses it.
const rehearsalVersion = "0.0.0"

// releaseVersion is a version of a release without the leading "v": a
// semantic version without build metadata, as internal/version accepts it
// from a tag.
var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx := context.Background()
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	var err error
	switch os.Args[1] {
	case "dist":
		version := flags.String("version", "", "the version of the release, without the leading v")
		out := flags.String("out", "", "the directory to write, which must not exist")
		repo := flags.String("repo", ".", "the directory of the repository")
		nfpm := flags.String("nfpm", "", "the program nFPM, which builds the packages (make nfpm)")
		parse(flags)
		err = runDist(ctx, os.Stdout, *repo, *version, *out, *nfpm)
	case "check":
		version := flags.String("version", "", "the version of the release, without the leading v")
		dir := flags.String("dir", "", "the directory that dist wrote")
		repo := flags.String("repo", ".", "the directory of the repository")
		parse(flags)
		err = runCheck(ctx, os.Stdout, *repo, *version, *dir)
	case "starttime":
		binary := flags.String("binary", "", "the binary of starshift")
		runs := flags.Int("runs", 20, "the number of counted starts")
		limit := flags.Duration("limit", 50*time.Millisecond, "the greatest median")
		parse(flags)
		err = runStartTime(ctx, os.Stdout, *binary, *runs, *limit)
	case "serve":
		version := flags.String("version", "", "the version of the release, without the leading v")
		dir := flags.String("dir", "", "the folder that holds the files of the release")
		addr := flags.String("addr", "127.0.0.1:0", "the loopback address and port to listen on")
		limit := flags.Duration("limit", 30*time.Minute, "the longest time to serve")
		parse(flags)
		signals, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		err = runServe(signals, os.Stdout, *dir, *version, *addr, *limit)
		stop()
	case "formula":
		version := flags.String("version", "", "the version of the release, without the leading v")
		dir := flags.String("dir", "", "the folder that holds the files of the release")
		base := flags.String("base-url", releasesBase, "the address of the releases, or a file:// folder for a test")
		parse(flags)
		err = runFormula(os.Stdout, *version, *dir, *base)
	case "aur":
		version := flags.String("version", "", "the version of the release, without the leading v")
		dir := flags.String("dir", "", "the folder that holds the files of the release")
		out := flags.String("out", "", "the folder to write, which must not exist")
		parse(flags)
		err = runAUR(os.Stdout, *version, *dir, *out)
	case "notes":
		version := flags.String("version", "", "the version of the release, without the leading v")
		repo := flags.String("repo", ".", "the directory of the repository")
		parse(flags)
		err = runNotes(os.Stdout, *repo, *version)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func parse(flags *flag.FlagSet) {
	if err := flags.Parse(os.Args[2:]); err != nil || flags.NArg() != 0 {
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: release dist -version V -out DIR -nfpm FILE [-repo DIR]")
	fmt.Fprintln(os.Stderr, "       release check -version V -dir DIR [-repo DIR]")
	fmt.Fprintln(os.Stderr, "       release starttime -binary FILE [-runs N] [-limit D]")
	fmt.Fprintln(os.Stderr, "       release notes -version V [-repo DIR]")
	fmt.Fprintln(os.Stderr, "       release serve -version V -dir DIR [-addr HOST:PORT] [-limit D]")
	fmt.Fprintln(os.Stderr, "       release formula -version V -dir DIR [-base-url URL]")
	fmt.Fprintln(os.Stderr, "       release aur -version V -dir DIR -out DIR")
	os.Exit(2)
}

// checkVersion returns an error when version is no version of a release.
func checkVersion(version string) error {
	if !releaseVersion.MatchString(version) {
		return fmt.Errorf("-version: %q is no version of a release, such as 1.4.2 or 1.5.0-rc.1", version)
	}
	return nil
}

// errProblems reports that a check found problems, which it has printed.
var errProblems = errors.New("the check found problems")

// report writes each problem on a line of its own and returns errProblems
// when there is one.
func report(out io.Writer, problems []string) error {
	for _, p := range problems {
		if _, err := fmt.Fprintln(out, "problem:", p); err != nil {
			return err
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %d", errProblems, len(problems))
	}
	return nil
}
