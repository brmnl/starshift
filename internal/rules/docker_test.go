package rules

import (
	"go/ast"
	"strconv"
	"strings"
	"testing"
)

// dockerProgram is the name of the command-line program of Docker.
const dockerProgram = "docker"

// dockerModules returns the beginnings of the import paths of the modules
// that hold a client of Docker Engine.
func dockerModules() []string {
	return []string{"github.com/docker/", "github.com/moby/"}
}

// dockerPlaces returns the packages of the product that may talk to
// Docker Engine: the one interface of rule 3. The package does not exist
// when this is written; it is named so that the rule holds from its first
// file on.
func dockerPlaces() []place {
	return []place{
		{pkg: "internal/engine", reason: "the one interface to Docker Engine and its implementation over the engine stream (HST-032)"},
	}
}

// dockerFixtures returns the test support packages that start the docker
// program as a fixture of tests. The rule has no exception in its text;
// docs/open-decisions.md, D-042, holds the question, and this table holds
// its reading: the rule concerns Docker Engine on servers, and a fixture
// of tests is another place.
func dockerFixtures() []place {
	return []place{
		{pkg: "internal/testserver", reason: "builds, starts and removes the container of the test server on the Docker Engine of the machine that runs the integration tests"},
	}
}

// dockerPhrases returns the texts outside these places that begin with
// the name of the docker program and start nothing.
func dockerPhrases() []phrase {
	return []phrase{
		{
			pkg: "internal/cli", start: dockerProgram,
			reason: "the check local.docker_client of doctor (OPR-024): the name under which the program is looked for in the absolute entries of PATH. " +
				"The package starts no program: the table of startSites() holds no function of it, so the program is found and never started. " +
				"Its version, Buildx and the engine are left to the operation that builds",
		},
	}
}

func dockerRule() rule {
	return rule{
		text:    "all Docker access goes through one interface: no package other than internal/engine imports a client of Docker Engine or names the docker program to start it",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 3; AGENTS.md, \"Rules that tools do not enforce\"; docs/open-decisions.md, D-042",
		exception: "a test support package that starts docker as a fixture goes into dockerFixtures() in internal/rules/docker_test.go with the reason; " +
			"a text that names the program and starts nothing goes into dockerPhrases(); another package of the product needs an answer to D-042 first",
	}
}

// The check reads the imports and the texts of product code and of the
// test support packages. It cannot see a program whose name is put
// together from parts or arrives as a value, or a request that reaches
// the socket of an engine by another way, such as a connection that a
// package opens itself; TestProductCode_OpensNoConnection covers that
// way.
func TestProductCode_ReachesDockerThroughOneInterface(t *testing.T) {
	t.Parallel()
	files := loadModule(t)
	var scope []*source
	for _, file := range files {
		if !below(file.pkg, toolsDir) {
			scope = append(scope, file)
		}
	}
	for _, fixture := range dockerFixtures() {
		if !within(fixture.pkg, testSupport()) {
			t.Errorf("dockerFixtures(): got %s, which testSupport() does not name, want test support packages only", fixture.pkg)
		}
	}
	allowed := append(dockerPlaces(), dockerFixtures()...)
	report(t, dockerRule(), checkDocker(scope, allowed, dockerModules(), dockerPhrases()))
}

// checkDocker reports, outside the allowed packages, every import of a
// module that holds a client of Docker Engine and every text that names
// the docker program as a program to start.
func checkDocker(files []*source, allowed []place, modules []string, phrases []phrase) []finding {
	var findings []finding
	used := map[int]bool{}
	for _, file := range files {
		if within(file.pkg, allowed) {
			continue
		}
		for _, spec := range file.syntax.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			for _, module := range modules {
				if strings.HasPrefix(imported, module) {
					findings = append(findings, file.at(spec, "got an import of %s, a client of Docker Engine, want it in the packages of dockerPlaces() only", imported))
				}
			}
		}
		file.texts(func(_ *ast.FuncDecl, literal *ast.BasicLit, text string) {
			if namesProgram(text, []string{dockerProgram}) && !excused(file.pkg, text, phrases, used) {
				findings = append(findings, file.at(literal, "got the text %s, which names the docker program, want that in the packages of dockerPlaces() only", abbreviate(text)))
			}
		})
	}
	return append(findings, unusedPhrases(files, phrases, used, "dockerPhrases()")...)
}

func TestCheckDocker(t *testing.T) {
	allowed := []place{
		{pkg: "internal/engine", reason: "the sample"},
		{pkg: "internal/fixture", reason: "the sample"},
	}
	tests := []struct {
		name    string
		texts   map[string]string
		phrases []phrase
		also    []string
	}{
		{
			name: "engine_and_fixture",
			texts: map[string]string{
				"internal/engine/stream/stream.go": `package stream

import "github.com/moby/moby/client"

const relay = "docker system dial-stdio"

func version() string { return client.MaxAPIVersion }
`,
				"internal/fixture/fixture.go": `package fixture

func program() string { return "docker" }
`,
			},
		},
		{
			name: "texts_that_start_nothing",
			texts: map[string]string{"internal/app/app.go": `package app

func protected() []string {
	return []string{"/var/lib/docker", "/var/run/docker.sock", "docker_socket", "access to Docker on a server is root access"}
}
`},
		},
		{
			name: "client_imported_outside_the_engine",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"context"

	"github.com/moby/moby/client" // finding
	docker "github.com/docker/docker/client" // finding
)

func ping(ctx context.Context, c *client.Client, d *docker.Client) {}
`},
		},
		{
			name: "program_named_outside_the_engine",
			texts: map[string]string{"internal/app/app.go": `package app

func commands() [][]string {
	return [][]string{
		{"docker", "ps"}, // finding
		{"/usr/bin/docker", "info"}, // finding
		{"env -u DOCKER_HOST docker system dial-stdio"}, // finding
	}
}
`},
		},
		{
			name: "phrase_with_a_reason",
			texts: map[string]string{"internal/app/app.go": `package app

const message = "docker is not installed on the server"

const other = "docker run --rm" // finding
`},
			phrases: []phrase{{pkg: "internal/app", start: "docker is not installed", reason: "a message"}},
		},
		{
			name:    "phrase_that_covers_nothing",
			texts:   map[string]string{"internal/app/app.go": "package app\n"},
			phrases: []phrase{{pkg: "internal/app", start: "docker is not installed", reason: "a message"}},
			also:    []string{"internal/app:0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkDocker(sample(t, tt.texts), allowed, dockerModules(), tt.phrases), tt.texts, tt.also...)
		})
	}
}
