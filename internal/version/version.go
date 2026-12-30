// Package version reports what the running program is: its version, the
// source revision it was built from and its platform. The values come from
// the build information that the Go toolchain records in the binary.
package version

import (
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

// Development is the version of a build that was not made from a release
// tag. It is a valid semantic version that is lower than every release.
const Development = "0.0.0-dev"

// Build describes the running program.
type Build struct {
	// Version is the version number without a leading "v".
	Version string
	// Revision is the source revision, with the suffix "+dirty" when the
	// source tree was modified. It is empty when the build recorded none.
	Revision string
	// Time is the commit time of the revision. It is zero when the build
	// recorded none.
	Time time.Time
	// Platform is the operating system and the processor architecture.
	Platform string
}

// Current returns the build information of the running program.
func Current() Build {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		info = nil
	}
	return FromBuildInfo(info, runtime.GOOS+"/"+runtime.GOARCH)
}

// FromBuildInfo derives a Build from the build information of a binary.
// A nil info gives a development build without a revision.
func FromBuildInfo(info *debug.BuildInfo, platform string) Build {
	build := Build{Version: Development, Platform: platform}
	if info == nil {
		return build
	}
	if isRelease(info.Main.Version) {
		build.Version = strings.TrimPrefix(info.Main.Version, "v")
	}
	modified := false
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			build.Revision = setting.Value
		case "vcs.time":
			if t, err := time.Parse(time.RFC3339, setting.Value); err == nil {
				build.Time = t.UTC()
			}
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if modified && build.Revision != "" {
		build.Revision += "+dirty"
	}
	return build
}

// isRelease reports whether v is the version of a release tag: a semantic
// version with a leading "v", without build metadata, that is no
// pseudo-version of the Go toolchain.
func isRelease(v string) bool {
	return semanticVersion().MatchString(v) && !pseudoVersion().MatchString(v)
}

func semanticVersion() *regexp.Regexp {
	return regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
}

// pseudoVersion matches the versions that the Go toolchain gives to a
// revision without a tag: they end with a timestamp and a revision prefix.
func pseudoVersion() *regexp.Regexp {
	return regexp.MustCompile(`[.-][0-9]{14}-[0-9a-f]{12}$`)
}
