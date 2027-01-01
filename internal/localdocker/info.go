package localdocker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const (
	// buildxPlugin is the name under which the docker program lists its
	// Buildx plugin.
	buildxPlugin = "buildx"

	// The pair of the driver status of an engine that uses the containerd
	// image store (docs/design/assumptions.md, F-580).
	storeKey   = "driver-type"
	storeValue = "io.containerd.snapshotter.v1"

	// The oldest version of Buildx that a build accepts
	// (docs/spec/03-build-and-images.md, IMG-046).
	minimumBuildxMajor = 0
	minimumBuildxMinor = 31
	minimumBuildxPatch = 0

	// maxVersionDigits is the largest number of digits of one number of a
	// version.
	maxVersionDigits = 6
)

// Version is a version of three numbers, as Buildx carries it.
type Version struct {
	Major int
	Minor int
	Patch int
}

// MinimumBuildx returns the oldest version of Buildx that a build
// accepts.
func MinimumBuildx() Version {
	return Version{Major: minimumBuildxMajor, Minor: minimumBuildxMinor, Patch: minimumBuildxPatch}
}

// String returns the version in the form "0.31.0".
func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// AtLeast reports whether v is the version minimum or a later one.
func (v Version) AtLeast(minimum Version) bool {
	switch {
	case v.Major != minimum.Major:
		return v.Major > minimum.Major
	case v.Minor != minimum.Minor:
		return v.Minor > minimum.Minor
	}
	return v.Patch >= minimum.Patch
}

// parseVersion reads a version of three numbers from a text such as
// "0.30.1", "v0.39.1" or "v0.39.1-desktop.1": an optional "v", three
// numbers with a dot between them, and then the end of the text or a
// suffix that begins with "-", "+" or "~". It reports false for every
// other text.
func parseVersion(text string) (Version, bool) {
	rest := strings.TrimPrefix(strings.TrimSpace(text), "v")
	var numbers [3]int
	for i := range numbers {
		if i > 0 {
			if !strings.HasPrefix(rest, ".") {
				return Version{}, false
			}
			rest = rest[1:]
		}
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			numbers[i] = numbers[i]*10 + int(rest[digits]-'0')
			digits++
			if digits > maxVersionDigits {
				return Version{}, false
			}
		}
		if digits == 0 {
			return Version{}, false
		}
		rest = rest[digits:]
	}
	if rest != "" && !strings.ContainsRune("-+~", rune(rest[0])) {
		return Version{}, false
	}
	return Version{Major: numbers[0], Minor: numbers[1], Patch: numbers[2]}, true
}

// ImageStore is the image store of a Docker Engine.
type ImageStore int

// The image stores of a Docker Engine.
const (
	// StoreUnknown: the engine did not answer.
	StoreUnknown ImageStore = iota
	// StoreContainerd is the containerd image store, which holds an image
	// index.
	StoreContainerd
	// StoreClassic is the image store of the storage drivers of the
	// engine, which holds no image index.
	StoreClassic
)

// Buildx is what the docker program states about its Buildx plugin.
type Buildx struct {
	// Installed states that the program lists the plugin.
	Installed bool
	// Path is the path of the plugin, as the program states it.
	Path string
	// Stated is the version as the program states it, and Version that
	// version in numbers. Known is false for a text that names no version
	// of three numbers.
	Stated  string
	Version Version
	Known   bool
	// Problem is what the program reports for a plugin that it cannot
	// use, in a form that is safe to show. It is empty for a plugin that
	// can be used.
	Problem string
}

// Engine is what the docker program states about the Docker Engine that
// it reaches.
type Engine struct {
	// Answers states that the engine answered the program.
	Answers bool
	// Problem is what the program reports for an engine that does not
	// answer, in a form that is safe to show.
	Problem string
	// Version is the version of the engine, and StorageDriver the name of
	// its storage driver, as the engine states them.
	Version       string
	StorageDriver string
	// Store is the image store of the engine.
	Store ImageStore
	// InsecureRanges holds the address ranges that the registry settings
	// of the engine reach without TLS, as prefixes such as 127.0.0.0/8
	// (F-951).
	InsecureRanges []string
	// InsecureRegistries holds the registries that the registry settings
	// of the engine name and reach without verified TLS, by their address
	// (F-951).
	InsecureRegistries []string
}

// Info is what the docker program states about itself, about its Buildx
// plugin and about the Docker Engine that it reaches.
type Info struct {
	// ClientVersion is the version of the docker program, as it states
	// it.
	ClientVersion string
	Buildx        Buildx
	Engine        Engine
}

// infoQuery returns the arguments of the query that Info starts. The
// program prints one JSON object: its own description under ClientInfo,
// with the plugins that it finds, and what the engine answered. The
// query changes nothing.
func infoQuery() []string {
	return []string{"info", "--format", "{{json .}}"}
}

// Info asks the docker program for its version, for its Buildx plugin
// and for the Docker Engine that it reaches. An engine that does not
// answer is no error: Info states it. The errors are those of a query
// that has no answer; see QueryError and ErrNotFound.
func (c *Client) Info(ctx context.Context) (Info, error) {
	a, err := c.query(ctx, infoQuery())
	if err != nil {
		return Info{}, err
	}
	info, understood := parseInfo(a.stdout)
	if !understood {
		if a.failed && strings.TrimSpace(a.stdout) == "" {
			return Info{}, &QueryError{Query: a.query, Reason: "the program failed: " + a.message}
		}
		return Info{}, a.misunderstood()
	}
	if !info.Engine.Answers && info.Engine.Problem == "" {
		info.Engine.Problem = a.message
	}
	return info, nil
}

// infoDocument holds the members that are read of the JSON object that
// "docker info --format {{json .}}" prints.
//
// Docker 29.1.3 with Buildx 0.30.1 was observed on 31 December 2026: the
// object holds the members below; for an engine that does not answer the
// program prints the object with an empty ServerVersion, writes the
// reason to standard error and ends with the exit status 1. The pair of
// DriverStatus that names the containerd image store is the one of
// docs/design/assumptions.md, F-580.
type infoDocument struct {
	ServerVersion string
	Driver        string
	DriverStatus  [][]string
	ServerErrors  []string
	// RegistryConfig holds the registry settings of the engine (F-951).
	RegistryConfig *struct {
		InsecureRegistryCIDRs []string
		IndexConfigs          map[string]*struct {
			Name   string
			Secure bool
		}
	}
	ClientInfo *struct {
		Version string
		Plugins []struct {
			Name    string
			Version string
			Path    string
			Err     json.RawMessage
		}
	}
}

// parseInfo reads the output of the query of Info. It reports false for
// a text that is not the JSON object of the program: one that does not
// parse, or that states no version of the program.
func parseInfo(output string) (Info, bool) {
	var document infoDocument
	if err := json.Unmarshal([]byte(output), &document); err != nil {
		return Info{}, false
	}
	if document.ClientInfo == nil || strings.TrimSpace(document.ClientInfo.Version) == "" {
		return Info{}, false
	}
	info := Info{ClientVersion: word(document.ClientInfo.Version)}
	for _, plugin := range document.ClientInfo.Plugins {
		if plugin.Name != buildxPlugin {
			continue
		}
		info.Buildx = Buildx{Installed: true, Path: word(plugin.Path), Stated: word(plugin.Version)}
		info.Buildx.Version, info.Buildx.Known = parseVersion(plugin.Version)
		if problem := strings.TrimSpace(string(plugin.Err)); problem != "" && problem != "null" {
			var text string
			if err := json.Unmarshal(plugin.Err, &text); err == nil {
				problem = text
			}
			info.Buildx.Problem = shown(problem)
		}
		break
	}
	if version := strings.TrimSpace(document.ServerVersion); version != "" {
		info.Engine = Engine{Answers: true, Version: word(version), StorageDriver: word(document.Driver), Store: StoreClassic}
		for _, pair := range document.DriverStatus {
			if len(pair) == 2 && pair[0] == storeKey && pair[1] == storeValue {
				info.Engine.Store = StoreContainerd
			}
		}
		if document.RegistryConfig != nil {
			for _, prefix := range document.RegistryConfig.InsecureRegistryCIDRs {
				info.Engine.InsecureRanges = append(info.Engine.InsecureRanges, word(prefix))
			}
			for _, index := range document.RegistryConfig.IndexConfigs {
				if index != nil && !index.Secure && index.Name != "" {
					info.Engine.InsecureRegistries = append(info.Engine.InsecureRegistries, word(index.Name))
				}
			}
			slices.Sort(info.Engine.InsecureRegistries)
		}
	} else if len(document.ServerErrors) > 0 {
		info.Engine.Problem = firstLine(document.ServerErrors[0])
	}
	return info, true
}
