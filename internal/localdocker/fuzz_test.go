package localdocker

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unicode"
	"unicode/utf8"
)

// seed returns the content of a file of the test data, for a fuzz test.
func seed(f *testing.F, name string) string {
	f.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // The file is one of the test data of the package.
	if err != nil {
		f.Fatalf("read the test data: got error %v, want none", err)
	}
	return string(data)
}

// safe fails the test when a text that is shown holds a character that
// cannot be printed, or is no valid text.
func safe(t *testing.T, what, text string) {
	t.Helper()
	if !utf8.ValidString(text) {
		t.Errorf("%s: got %q, want valid text", what, text)
	}
	for _, r := range text {
		if !unicode.IsPrint(r) {
			t.Errorf("%s: got %q with the character %U, want only characters that can be printed", what, text, r)
		}
	}
}

// The parser of the output of "docker info" never fails on any text, and
// what it returns for a text that it understands is safe to show.
func FuzzParseInfo(f *testing.F) {
	for _, name := range []string{"info.json", "info-engine-does-not-answer.json"} {
		f.Add(seed(f, name))
	}
	f.Add(`{"ServerVersion":"29.10.2","Driver":"overlay2","DriverStatus":[["driver-type"],["a","b","c"]],"ClientInfo":{"Version":"29.10.2","Plugins":[{"Name":"buildx","Version":"v0.39.1","Err":{"message":"x"}}]}}`)
	f.Add(`{"ServerErrors":["\n"],"ClientInfo":{"Version":"1","Plugins":[{"Name":"buildx","Err":"\u001b[31m"}]}}`)
	f.Add(`{"ClientInfo":null}`)
	f.Add("")
	f.Fuzz(func(t *testing.T, output string) {
		info, understood := parseInfo(output)
		if !understood {
			if !reflect.DeepEqual(info, Info{}) {
				t.Errorf("parseInfo: got %+v for a text that is not understood, want the zero value", info)
			}
			return
		}
		if info.ClientVersion == "" {
			t.Errorf("parseInfo: got no version of the program for a text that is understood")
		}
		if info.Engine.Answers != (info.Engine.Version != "") || info.Engine.Answers != (info.Engine.Store != StoreUnknown) {
			t.Errorf("parseInfo: got the engine %+v, want a version and an image store exactly for an engine that answers", info.Engine)
		}
		if !info.Buildx.Installed && info.Buildx != (Buildx{}) {
			t.Errorf("parseInfo: got %+v for a plugin that is not installed, want the zero value", info.Buildx)
		}
		for what, text := range map[string]string{
			"version of the program": info.ClientVersion, "path of Buildx": info.Buildx.Path, "version of Buildx": info.Buildx.Stated,
			"problem of Buildx": info.Buildx.Problem, "problem of the engine": info.Engine.Problem,
			"version of the engine": info.Engine.Version, "storage driver": info.Engine.StorageDriver,
		} {
			safe(t, what, text)
		}
	})
}

// The parser of the output of "docker buildx ls" never fails on any
// text, and what it returns is safe to show.
func FuzzParseBuilders(f *testing.F) {
	for _, name := range []string{"builders.jsonl", "builders-engine-does-not-answer.jsonl"} {
		f.Add(seed(f, name))
	}
	f.Add(`{"Name":"a","Driver":"docker-container","Nodes":[{"Name":"a0","Status":"inactive"},{"Name":"a1","Platforms":["linux/arm64*"," "],"Err":"x\ny"}]}{"Name":"b"}`)
	f.Add(`{"Name":"\u0000"} [] {"Name":"c"}`)
	f.Add("")
	f.Fuzz(func(t *testing.T, output string) {
		builders, understood := parseBuilders(output)
		if understood != (len(builders) > 0) {
			t.Errorf("parseBuilders: got %d builders and understood %t, want builders exactly for a text that is understood", len(builders), understood)
		}
		for _, builder := range builders {
			safe(t, "name of a builder", builder.Name)
			safe(t, "driver of a builder", builder.Driver)
			safe(t, "problem of a builder", builder.Problem)
			for _, node := range builder.Nodes {
				safe(t, "name of a node", node.Name)
				safe(t, "status of a node", node.Status)
				safe(t, "problem of a node", node.Problem)
				for _, platform := range node.Platforms {
					safe(t, "platform of a node", platform)
					if platform == "" {
						t.Errorf("platform of a node: got an empty text, want a platform")
					}
				}
			}
		}
	})
}

// The parser of a version never fails on any text, and a version that it
// reads is written again as the numbers of the text.
func FuzzParseVersion(f *testing.F) {
	for _, text := range []string{"0.30.1", "v0.39.1", "v0.39.1-desktop.1", "0.30.1+ds1-0ubuntu1", "dev", "", "0.31", "999999.999999.999999", "1.2.3.4"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		version, ok := parseVersion(text)
		if !ok {
			if version != (Version{}) {
				t.Errorf("parseVersion(%q): got %v for a text that names no version, want the zero value", text, version)
			}
			return
		}
		if version.Major < 0 || version.Minor < 0 || version.Patch < 0 {
			t.Errorf("parseVersion(%q): got %v, want no negative number", text, version)
		}
		again, ok := parseVersion(version.String())
		if !ok || again != version {
			t.Errorf("parseVersion(%q): got %v, which is read again as %v and %t", text, version, again, ok)
		}
		if !version.AtLeast(version) {
			t.Errorf("AtLeast: got that %v is older than itself", version)
		}
	})
}
