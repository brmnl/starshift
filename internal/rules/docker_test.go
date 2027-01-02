package rules

import (
	"fmt"
	"go/ast"
	"slices"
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
// Docker Engine on a server: the one interface of rule 3. A package of
// this table may import a client of Docker Engine, and it names the
// docker program of a server, which relays the requests of that
// interface (HST-032).
func dockerPlaces() []place {
	return []place{
		{pkg: "internal/engine", reason: "the one interface to Docker Engine on a server and its implementation over the engine stream (HST-032)"},
	}
}

// operatorPlace is the one package of the product that starts the docker
// program on the operator machine, with the functions of it that start a
// program. The entry covers the package alone and no package below it.
type operatorPlace struct {
	pkg string
	// functions holds the names of the functions that start the program,
	// as startSites() writes them.
	functions []string
	reason    string
}

// dockerOperator returns the one package that starts the docker program
// on the operator machine, the machine on which starshift runs. The
// package imports no client of Docker Engine: it starts the program,
// which it finds through the absolute entries of the search path
// (SEC-014), in the functions that the entry lists and nowhere else.
func dockerOperator() operatorPlace {
	return operatorPlace{
		pkg:       "internal/localdocker",
		functions: []string{"Client.command"},
		reason: "the docker program on the operator machine: the queries of doctor (OPR-024), and later the build and the local registry (IMG-016, IMG-033); " +
			"Client.command is the one function that creates a command, with the program that the lookup of the package found and an argument list",
	}
}

// dockerFixtures returns the test support packages that start the docker
// program as a fixture of tests: the third place of rule 3.
func dockerFixtures() []place {
	return []place{
		{pkg: "internal/testserver", reason: "builds, starts and removes the container of the test server on the Docker Engine of the machine that runs the integration tests"},
	}
}

// dockerPhrases returns the texts outside these places that begin with
// the name of the docker program and start nothing, each with its
// reason. The command doctor is not among them: it takes the name of the
// program from the package of the operator machine.
func dockerPhrases() []phrase {
	return []phrase{
		{pkg: "internal/cli", start: "docker container stop ", reason: "the repair that the command status shows for a container with an inherited label: a person runs the command on the server, and starshift starts nothing (docs/spec/14-operations.md, OPR-004)"},
		{pkg: "internal/operation", start: "docker container logs ", reason: "the next action of an error names the command with which a person reads the log of a kept container on the server"},
	}
}

func dockerRule() rule {
	return rule{
		text: "Docker is reached in three named places: Docker Engine on a server through the interface of internal/engine alone, " +
			"the docker program on the operator machine through the listed functions of internal/localdocker alone, and test fixtures in the listed test support packages; " +
			"no other package imports a client of Docker Engine or names the docker program to start it",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 3; AGENTS.md, \"Rules of the project\"",
		exception: "a test support package that starts docker as a fixture goes into dockerFixtures() in internal/rules/docker_test.go with the reason; " +
			"a function of internal/localdocker that starts the program goes into dockerOperator() and into startSites() in internal/rules/programs_test.go; " +
			"a text that names the program and starts nothing goes into dockerPhrases(); a second package of the product that starts docker needs a change of the rule first",
	}
}

// The check reads the imports and the texts of product code and of the
// test support packages, and the table of the functions that start a
// program. It cannot see a program whose name is put together from parts
// or arrives as a value, or a request that reaches the socket of an
// engine by another way, such as a connection that a package opens
// itself; TestProductCode_OpensNoConnection covers that way. Which
// functions start a program is the subject of
// TestProductCode_StartsPrograms: this check holds the table of that
// test against the functions that the rule lists.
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
	if operator := dockerOperator(); within(operator.pkg, testSupport()) || within(operator.pkg, dockerPlaces()) {
		t.Errorf("dockerOperator(): got %s, which another table of the rule names, want a package of the product that is its own place", operator.pkg)
	}
	allowed := append(dockerPlaces(), dockerFixtures()...)
	findings := checkDocker(scope, allowed, dockerOperator(), dockerModules(), dockerPhrases())
	report(t, dockerRule(), append(findings, checkDockerStarts(scope, dockerOperator(), startSites())...))
}

// checkDocker reports every import of a module that holds a client of
// Docker Engine outside the allowed packages, and every text that names
// the docker program as a program to start outside the allowed packages
// and the package of the operator machine. That package may name the
// program and may import no client: it reaches no Docker Engine itself.
func checkDocker(files []*source, allowed []place, operator operatorPlace, modules []string, phrases []phrase) []finding {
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
		if file.pkg == operator.pkg {
			continue
		}
		file.texts(func(_ *ast.FuncDecl, literal *ast.BasicLit, text string) {
			if namesProgram(text, []string{dockerProgram}) && !excused(file.pkg, text, phrases, used) {
				findings = append(findings, file.at(literal,
					"got the text %s, which names the docker program, want that in the packages of dockerPlaces() and dockerFixtures() and in the package of dockerOperator() only", abbreviate(text)))
			}
		})
	}
	return append(findings, unusedPhrases(files, phrases, used, "dockerPhrases()")...)
}

// checkDockerStarts holds the functions that the rule lists for the
// package of the operator machine against the table of the functions
// that start a program: the two name the same functions of the package,
// and each takes the program from the lookup of the package. It reports
// nothing for a package that does not exist yet.
func checkDockerStarts(files []*source, operator operatorPlace, sites []startSite) []finding {
	if !exists(files, operator.pkg) {
		return nil
	}
	var findings []finding
	var started []string
	for _, site := range sites {
		if site.pkg != operator.pkg {
			continue
		}
		started = append(started, site.function)
		if !slices.Contains(operator.functions, site.function) {
			findings = append(findings, finding{file: operator.pkg, text: fmt.Sprintf(
				"got the function %s in startSites(), which dockerOperator() does not list: want every function that starts the docker program listed there", site.function)})
		}
		if site.program != fromLookup {
			findings = append(findings, finding{file: operator.pkg, text: fmt.Sprintf(
				"got the function %s with the program named by %q in startSites(), want %q: the docker program is found through the absolute entries of the search path", site.function, site.program, fromLookup)})
		}
	}
	for _, function := range operator.functions {
		if !slices.Contains(started, function) {
			findings = append(findings, finding{file: operator.pkg, text: fmt.Sprintf(
				"got the function %s in dockerOperator(), which startSites() does not list: want the entry removed, or the function entered there", function)})
		}
	}
	return findings
}

func TestCheckDocker(t *testing.T) {
	allowed := []place{
		{pkg: "internal/engine", reason: "the sample"},
		{pkg: "internal/fixture", reason: "the sample"},
	}
	operator := operatorPlace{pkg: "internal/local", functions: []string{"Client.command"}, reason: "the sample"}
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
			name: "program_named_in_the_package_of_the_operator_machine",
			texts: map[string]string{"internal/local/query.go": `package local

const program = "docker"

func queries() [][]string {
	return [][]string{{"docker", "info", "--format", "{{json .}}"}, {"/usr/bin/docker", "buildx", "ls"}}
}
`},
		},
		{
			name: "client_imported_in_the_package_of_the_operator_machine",
			texts: map[string]string{"internal/local/query.go": `package local

import "github.com/moby/moby/client" // finding

const program = "docker"

func version() string { return client.MaxAPIVersion }
`},
		},
		{
			name: "program_named_below_the_package_of_the_operator_machine",
			texts: map[string]string{"internal/local/build/build.go": `package build

const program = "docker" // finding
`},
		},
		{
			name: "program_started_in_another_package",
			texts: map[string]string{
				"internal/cli/doctor.go": `package cli

import (
	"context"
	"os/exec"
)

func version(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", "version") // finding
	cmd.Env = []string{}
	return cmd.Output()
}
`,
				"internal/build/build.go": `package build

func arguments(builder string) []string {
	return []string{"/usr/local/bin/docker", "buildx", "build", "--builder", builder} // finding
}

const inspect = "docker buildx inspect" // finding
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
			expect(t, checkDocker(sample(t, tt.texts), allowed, operator, dockerModules(), tt.phrases), tt.texts, tt.also...)
		})
	}
}

func TestCheckDockerStarts(t *testing.T) {
	operator := operatorPlace{pkg: "internal/local", functions: []string{"Client.command"}, reason: "the sample"}
	const pkg = "internal/local:0"
	tests := []struct {
		name  string
		texts map[string]string
		sites []startSite
		also  []string
	}{
		{
			name:  "listed_function",
			texts: map[string]string{"internal/local/query.go": "package local\n"},
			sites: []startSite{
				{pkg: "internal/local", function: "Client.command", program: fromLookup, lookup: "lookPath", reason: "the sample"},
				{pkg: "internal/other", function: "command", program: fromParameter, reason: "the sample"},
			},
		},
		{
			name:  "function_that_the_rule_does_not_list",
			texts: map[string]string{"internal/local/query.go": "package local\n"},
			sites: []startSite{
				{pkg: "internal/local", function: "Client.command", program: fromLookup, lookup: "lookPath", reason: "the sample"},
				{pkg: "internal/local", function: "build", program: fromLookup, lookup: "lookPath", reason: "the sample"},
			},
			also: []string{pkg},
		},
		{
			name:  "listed_function_that_starts_nothing",
			texts: map[string]string{"internal/local/query.go": "package local\n"},
			also:  []string{pkg},
		},
		{
			name:  "program_that_is_not_looked_up",
			texts: map[string]string{"internal/local/query.go": "package local\n"},
			sites: []startSite{{pkg: "internal/local", function: "Client.command", program: fromParameter, reason: "the sample"}},
			also:  []string{pkg},
		},
		{
			name:  "package_that_does_not_exist",
			texts: map[string]string{"internal/other/other.go": "package other\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkDockerStarts(sample(t, tt.texts), operator, tt.sites), tt.texts, tt.also...)
		})
	}
}
