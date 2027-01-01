package main

import (
	"os"
	"strings"
	"testing"
)

// releaseTags are the build tags of the official program of Caddy, as its
// release configuration states them. They leave three database drivers out
// of the program.
const releaseTags = "nobadger,nomysql,nopgx"

// The build file of the image builds the program with the settings of the
// official program: its build tags, without cgo and without the paths of the
// build machine; and without the data of version control, so that the build
// is reproducible. Whether the program holds the modules of the official
// program is gate G5 of the image (DST-044), which compares the built program
// with the verified official program of the same Caddy version.
func TestBuildFile_UsesTheSettingsOfTheOfficialProgram(t *testing.T) {
	content, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"-tags " + releaseTags, "-trimpath", "-buildvcs=false", "CGO_ENABLED=0", "-mod=readonly", `-ldflags "-s -w"`, "./cmd/caddy"} {
		if !strings.Contains(string(content), setting) {
			t.Errorf("build file of the image: got no %q, want the setting of the official program", setting)
		}
	}
}
