package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
)

const (
	// acceptedFile is the list of accepted modules with their licences
	// (SEC-030), which a test of cmd/starshift compares with the program.
	acceptedFile = "cmd/starshift/testdata/accepted-modules.txt"
	// toolchainKey names the Go toolchain among the module texts.
	toolchainKey = "go"
	// toolchainLicence is the licence of the standard library and the
	// runtime of Go, which every binary holds.
	toolchainLicence = "BSD-3-Clause"
	// moduleLine begins the line of the notices that names a module and
	// its version.
	moduleLine = "Module: "
)

// licenceFile is the name of a file of a module that holds a licence text
// or a notice.
var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice)([.-][^/]*)?$`)

// namedText is a file of a module with its name.
type namedText struct {
	name    string
	content []byte
}

// readAcceptedFile reads the licence of every accepted module from the
// list of accepted modules: each line holds the path, the licence,
// "direct" or "indirect" and the origin.
func readAcceptedFile(repo string) (map[string]string, error) {
	content, err := os.ReadFile(filepath.Join(repo, acceptedFile)) //nolint:gosec // The path is an argument of the person who runs the command.
	if err != nil {
		return nil, err
	}
	return parseAccepted(string(content))
}

// parseAccepted reads the text of the list of accepted modules.
func parseAccepted(text string) (map[string]string, error) {
	licences := map[string]string{}
	for number, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 4 {
			return nil, fmt.Errorf("%s, line %d: got %q, want a path, a licence, direct or indirect, and the origin", acceptedFile, number+1, line)
		}
		licences[fields[0]] = fields[1]
	}
	return licences, nil
}

// moduleKey names a module at a version.
func moduleKey(path, version string) string { return path + "@" + version }

// moduleTexts returns the licence texts and notices of the modules that the
// binaries hold, from the module cache, each module confirmed against the
// checksum that the binary records, and those of the Go toolchain under
// toolchainKey.
func moduleTexts(ctx context.Context, repo string, infos map[platform]*debug.BuildInfo) (map[string][]namedText, error) {
	sums := map[string]string{}
	goVersion := ""
	for _, info := range infos {
		if goVersion != "" && info.GoVersion != goVersion {
			return nil, fmt.Errorf("the binaries were built with %s and %s", goVersion, info.GoVersion)
		}
		goVersion = info.GoVersion
		for _, m := range info.Deps {
			sums[moduleKey(m.Path, m.Version)] = m.Sum
		}
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	args := append([]string{"mod", "download", "-json", "--"}, sortedKeys(sums)...)
	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // The arguments are the modules that the binaries record.
	cmd.Dir = repo
	cmd.Env = append(goEnvironment(), "GOFLAGS=-mod=readonly")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go mod download: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	texts := map[string][]namedText{}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var m struct{ Path, Version, Dir, Sum, Error string }
		if err := decoder.Decode(&m); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go mod download: %w", err)
		}
		key := moduleKey(m.Path, m.Version)
		want, found := sums[key]
		switch {
		case m.Error != "":
			return nil, fmt.Errorf("go mod download %s: %s", key, m.Error)
		case !found:
			return nil, fmt.Errorf("go mod download reported %s, which no binary holds", key)
		case m.Sum != want:
			return nil, fmt.Errorf("the module %s has the checksum %s in the module cache and %s in the binary", key, m.Sum, want)
		}
		files, err := licenceTexts(m.Dir)
		if err != nil {
			return nil, fmt.Errorf("the module %s: %w", key, err)
		}
		texts[key] = files
	}
	for key := range sums {
		if texts[key] == nil {
			return nil, fmt.Errorf("go mod download did not report the module %s", key)
		}
	}
	root, err := goEnv(ctx, repo, "GOROOT")
	if err != nil {
		return nil, err
	}
	if version, err := goEnv(ctx, repo, "GOVERSION"); err != nil {
		return nil, err
	} else if version != goVersion {
		return nil, fmt.Errorf("the Go command is %s, and the binaries were built with %s", version, goVersion)
	}
	content, err := os.ReadFile(filepath.Join(root, "LICENSE")) //nolint:gosec // The folder is the one that the Go command names.
	if err != nil {
		return nil, fmt.Errorf("the licence of the Go toolchain: %w", err)
	}
	texts[toolchainKey] = []namedText{{name: "LICENSE", content: content}}
	return texts, nil
}

// licenceTexts returns the files of the root folder of a module that hold a
// licence or a notice, in the order of their names.
func licenceTexts(dir string) ([]namedText, error) {
	if dir == "" {
		return nil, errors.New("the module is not in the module cache")
	}
	tree := os.DirFS(dir)
	entries, err := fs.ReadDir(tree, ".")
	if err != nil {
		return nil, err
	}
	var texts []namedText
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !licenceFile.MatchString(entry.Name()) {
			continue
		}
		content, err := fs.ReadFile(tree, entry.Name())
		if err != nil {
			return nil, err
		}
		texts = append(texts, namedText{name: entry.Name(), content: content})
	}
	if len(texts) == 0 {
		return nil, fmt.Errorf("no licence file in %s", dir)
	}
	return texts, nil
}

// goEnv returns the value of one variable of the Go command.
func goEnv(ctx context.Context, repo, name string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "env", name) //nolint:gosec // The name is a constant of this command.
	cmd.Dir = repo
	cmd.Env = goEnvironment()
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", name, err)
	}
	return strings.TrimSpace(string(output)), nil
}

// noticesFile returns the notices file of an archive (DST-033): the notice
// of the project, a list of the software that the binary holds with the
// licence of each, and for each the licence texts and notices of its
// source. Each module has a line "Module: <path> <version>".
func noticesFile(notice []byte, info *debug.BuildInfo, accepted map[string]string, texts map[string][]namedText) ([]byte, error) {
	rule := strings.Repeat("=", 78)
	var b bytes.Buffer
	b.Write(bytes.TrimRight(notice, "\n"))
	b.WriteString("\n\n" + rule + "\nThird-party software\n" + rule + "\n\n")
	b.WriteString("The program starshift holds the following software. Each is listed with\n")
	b.WriteString("its licence and followed by the licence texts and notices of its source.\n\n")
	type entry struct {
		title, licence string
		key            string
	}
	entries := []entry{{title: "Go standard library and runtime " + info.GoVersion, licence: toolchainLicence, key: toolchainKey}}
	deps := slices.Clone(info.Deps)
	slices.SortFunc(deps, func(a, b *debug.Module) int { return strings.Compare(a.Path, b.Path) })
	for _, m := range deps {
		licence, found := accepted[m.Path]
		if !found {
			return nil, fmt.Errorf("the module %s is not in %s", m.Path, acceptedFile)
		}
		entries = append(entries, entry{title: moduleLine + m.Path + " " + m.Version, licence: licence, key: moduleKey(m.Path, m.Version)})
	}
	for _, e := range entries {
		fmt.Fprintf(&b, "- %s (%s)\n", e.title, e.licence)
	}
	for _, e := range entries {
		files := texts[e.key]
		if len(files) == 0 {
			return nil, fmt.Errorf("no licence text for %s", e.title)
		}
		fmt.Fprintf(&b, "\n%s\n%s\nLicence: %s\n", rule, e.title, e.licence)
		for _, f := range files {
			fmt.Fprintf(&b, "\n--- %s ---\n\n", f.name)
			b.Write(bytes.TrimRight(f.content, "\n"))
			b.WriteString("\n")
		}
	}
	return b.Bytes(), nil
}
