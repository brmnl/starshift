package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/secret"
)

// The keys of the configuration that state what a project builds, and
// the name of the entry that marks a Git working tree.
const (
	keyBuild      = "build"
	keyImage      = "image"
	keyServices   = "services"
	sourceCommit  = "commit"
	gitFolder     = ".git"
	programDocker = "docker"
	programGit    = "git"
)

// diagnosedProject is what the checks of doctor read of a configuration
// that is loaded.
type diagnosedProject struct {
	loaded *static.Loaded
	// root is the absolute path of the project root, the folder of the
	// configuration file.
	root      string
	inventory *inventory.Inventory
	hooks     map[hook.Point][]hook.Entry
	secrets   []secret.Definition
	needs     buildNeeds
}

// diagnose reads from a loaded configuration what the checks need. An
// error means that the effective configuration is not one that the
// validation accepted.
func diagnose(loaded *static.Loaded) (*diagnosedProject, error) {
	root, err := filepath.Abs(loaded.Config.Source.Root)
	if err != nil {
		return nil, fmt.Errorf("find the project root: %w", err)
	}
	inv, err := inventory.New(loaded.Effective)
	if err != nil {
		return nil, fmt.Errorf("build the inventory: %w", err)
	}
	hooks, err := hook.Entries(loaded.Effective)
	if err != nil {
		return nil, fmt.Errorf("read the hook entries: %w", err)
	}
	secrets, err := secret.Definitions(loaded.Effective)
	if err != nil {
		return nil, fmt.Errorf("read the definitions of the secrets: %w", err)
	}
	return &diagnosedProject{
		loaded:    loaded,
		root:      root,
		inventory: inv,
		hooks:     hooks,
		secrets:   secrets,
		needs:     needsOf(loaded.Effective, inv),
	}, nil
}

// buildNeeds states which operations with images a configuration uses.
// A prerequisite is needed only for an operation that the configuration
// uses (docs/spec/17-distribution-and-compatibility.md, DST-017).
type buildNeeds struct {
	// builds states that starshift builds an image of the configuration,
	// and built names the first service whose image it builds.
	builds bool
	built  string
	// transfer states that an image with a version has no registry
	// address and is delivered through the local registry, and
	// transferred names that image.
	transfer    bool
	transferred string
	// source is the value of build.source: commit or working_tree.
	source string
	// builder is the value of build.builder, or empty.
	builder string
	// platforms holds the platforms of a build: those of build.platforms,
	// or without the key those of the servers that run an image that is
	// built.
	platforms []string
}

// needsOf reads what a valid effective configuration builds and how its
// images reach the servers.
//
// A service without the keys image and build runs the project image,
// which is built unless the top-level build is false. A service with a
// build map has an image of its own that is built, and build: false
// declares an image that is never built. An image with a version whose
// repository has no registry address, where registry.server names none,
// is delivered through the local registry. A service with image alone
// runs an external image, which is neither built nor delivered.
func needsOf(effective *config.Effective, inv *inventory.Inventory) buildNeeds {
	top := effective.Document
	build := nodeAt(top, keyBuild)
	needs := buildNeeds{source: wordAt(build, "source"), builder: wordAt(build, "builder")}
	if needs.source == "" {
		needs.source = sourceCommit
	}
	registry := wordAt(nodeAt(top, "registry"), "server")
	var servers []string
	for _, service := range inv.Services {
		if !service.Enabled {
			continue
		}
		definition := nodeAt(nodeAt(top, keyServices), service.Name)
		own, image := nodeAt(definition, keyBuild), nodeAt(definition, keyImage)
		var builds, versioned bool
		repository := wordAt(definition, keyImage)
		switch {
		case own != nil:
			builds, versioned = own.Kind == config.KindMap, true
		case image == nil:
			builds, versioned = build != nil && build.Kind == config.KindMap, true
			repository = wordAt(top, keyImage)
		}
		if versioned && registry == "" && config.RegistryOf(repository) == "" && !needs.transfer {
			needs.transfer, needs.transferred = true, repository
		}
		if !builds {
			continue
		}
		if !needs.builds {
			needs.builds, needs.built = true, service.Name
		}
		for _, name := range service.Servers {
			if !slices.Contains(servers, name) {
				servers = append(servers, name)
			}
		}
	}
	if platforms := nodeAt(build, "platforms"); platforms != nil && platforms.Kind == config.KindList {
		for _, item := range platforms.Items {
			needs.platforms = append(needs.platforms, item.Text)
		}
		return needs
	}
	for _, server := range inv.Servers {
		if slices.Contains(servers, server.Name) && !slices.Contains(needs.platforms, server.Platform) {
			needs.platforms = append(needs.platforms, server.Platform)
		}
	}
	return needs
}

// nodeAt returns the value of a key of a map of the configuration, or
// nil for a value that is no map and for a key that the map does not
// hold.
func nodeAt(holder *config.Node, key string) *config.Node {
	if holder == nil || holder.Kind != config.KindMap {
		return nil
	}
	if entry, found := holder.Entry(key); found {
		return entry.Value
	}
	return nil
}

// wordAt returns the text of a scalar under a key of a map of the
// configuration, or the empty string.
func wordAt(holder *config.Node, key string) string {
	if value := nodeAt(holder, key); value != nil && value.Kind == config.KindScalar {
		return value.Text
	}
	return ""
}

// workTree returns the nearest directory, from the project root upwards,
// that holds an entry with the name of the folder of Git: the root of
// the Git working tree that the project lies in. It reports false when
// no directory on the way holds one. Only the existence of the entry is
// read, and Git is not started.
func workTree(root string) (string, bool) {
	for directory := root; ; {
		if _, err := os.Lstat(filepath.Join(directory, gitFolder)); err == nil {
			return directory, true
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", false
		}
		directory = parent
	}
}
