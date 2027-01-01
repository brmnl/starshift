package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/localdocker"
)

// What the tests of the two checks of doctor that ask Docker share. No
// test starts the docker program of the machine: the search path of an
// invocation holds a stand-in, which is the test binary under the name
// of the program. The stand-in answers each query from a file of the
// test and records every start. It reaches no Docker Engine.

const (
	// programDocker is the name under which the docker program is looked
	// up.
	programDocker = localdocker.Program
	// The files of the stand-in for the docker program, in its own
	// directory.
	dockerRepliesFile = "docker.replies.json"
	dockerStartsFile  = "docker.starts.jsonl"
	// noEngine is what the docker program writes for an engine that does
	// not answer.
	noEngine = "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: " +
		"dial unix /var/run/docker.sock: connect: no such file or directory\n"
	// standInQueryLimit is the time that a query has for its answer in a
	// test in which a query never answers. It is the time of every query
	// of the run, so a stand-in that answers, and one that hangs, must
	// start and record its start within it, which takes more than a
	// fraction of a second on a loaded machine. It is the time that the
	// transport gives a control command to a stand-in for the client,
	// which the tests of the commands that contact servers rely on.
	standInQueryLimit = 5 * time.Second
)

// dockerReply is what the stand-in for the docker program does for one
// query.
type dockerReply struct {
	// Stdout and Stderr are written to the two output streams, and
	// Status is the exit status.
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Status int    `json:"status"`
	// Hang makes the stand-in stay until it is killed, without an answer.
	Hang bool `json:"hang"`
}

// standInDocker acts as the docker program. It records how it was
// started in its own directory and then answers the query from the file
// beside it, which holds a reply for each query by its arguments, joined
// with spaces. A query without a reply fails, so a test notices a start
// that it did not expect.
func standInDocker() {
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	working, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	record, err := json.Marshal(standInStart{Args: os.Args[1:], Env: os.Environ(), Dir: working})
	if err != nil {
		panic(err)
	}
	starts, err := openShared(func() (*os.File, error) {
		return directory.OpenFile(dockerStartsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	})
	if err != nil {
		panic(err)
	}
	if _, err := starts.Write(append(record, '\n')); err != nil {
		panic(err)
	}
	if err := starts.Close(); err != nil {
		panic(err)
	}
	data, err := directory.ReadFile(dockerRepliesFile)
	if err != nil {
		panic(err)
	}
	replies := map[string]dockerReply{}
	if err := json.Unmarshal(data, &replies); err != nil {
		panic(err)
	}
	reply, known := replies[strings.Join(os.Args[1:], " ")]
	if !known {
		reply = dockerReply{Stderr: "the stand-in has no reply for these arguments\n", Status: 64}
	}
	if reply.Hang {
		// The files of a stand-in that hangs lie in the folder of the
		// stand-in for the client, where the site looks for them.
		client, err := os.OpenRoot(filepath.Dir(filepath.Dir(os.Args[0])))
		if err != nil {
			panic(err)
		}
		hang(client, programDocker)
		syscall.Exit(70)
	}
	if _, err := os.Stdout.WriteString(reply.Stdout); err != nil {
		panic(err)
	}
	if _, err := os.Stderr.WriteString(reply.Stderr); err != nil {
		panic(err)
	}
	// The stand-in is a process of its own. It ends here, without the
	// pause that the race detector adds to the orderly end of a process.
	syscall.Exit(reply.Status)
}

// dockerBuilder is one builder that the stand-in lists.
type dockerBuilder struct {
	Name    string
	Driver  string
	Current bool
	// Status is the state of the one node of the builder, and Platforms
	// holds the platforms that the node states.
	Status    string
	Platforms []string
	// Err is what Buildx reports for a builder that it cannot use.
	Err string
}

// dockerAnswers is what the stand-in for the docker program states.
type dockerAnswers struct {
	// Client is the version of the program, Buildx the version of the
	// Buildx plugin, and Engine the version of the Docker Engine. Without
	// Buildx the program lists no such plugin, and without Engine the
	// engine does not answer.
	Client string
	Buildx string
	Engine string
	// BuildxErr is what the program reports for a plugin that it cannot
	// use.
	BuildxErr string
	// Classic makes the engine one with the classic image store.
	Classic  bool
	Builders []dockerBuilder
	// Info and List take the place of the reply to the query of the
	// program and to the query of the builders.
	Info *dockerReply
	List *dockerReply
}

// The builders of the tests.
func defaultBuilder() dockerBuilder {
	return dockerBuilder{Name: "default", Driver: "docker", Current: true, Status: "running", Platforms: []string{"linux/amd64", "linux/amd64/v2", "linux/arm64", "linux/386"}}
}

func remoteBuilder() dockerBuilder {
	return dockerBuilder{Name: "remote-amd64", Driver: "docker-container", Status: "running", Platforms: []string{"linux/amd64*", "linux/arm64"}}
}

// dockerInOrder returns the answers of an operator machine on which a
// build has what it needs: Docker with Buildx at a supported version, an
// engine with the containerd image store, and the default builder.
func dockerInOrder() dockerAnswers {
	return dockerAnswers{Client: "29.10.2", Buildx: "v0.39.1", Engine: "29.10.2", Builders: []dockerBuilder{defaultBuilder()}}
}

// changed returns answers with a change.
func (a dockerAnswers) changed(change func(*dockerAnswers)) *dockerAnswers {
	a.Builders = slices.Clone(a.Builders)
	change(&a)
	return &a
}

// infoKey and buildersKey return the keys of the replies of the two
// queries: their arguments, joined with spaces.
func infoKey() string     { return strings.Join(localdocker.Queries()[0], " ") }
func buildersKey() string { return strings.Join(localdocker.Queries()[1], " ") }

// replies returns the replies of the stand-in for the answers, in the
// form in which the docker program prints them.
func (a dockerAnswers) replies(t *testing.T) map[string]dockerReply {
	t.Helper()
	encode := func(value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encode an answer of the stand-in: got error %v, want none", err)
		}
		return string(data) + "\n"
	}
	plugins := []map[string]any{{"Name": "compose", "Version": "v2.40.3", "Path": "/usr/libexec/docker/cli-plugins/docker-compose"}}
	switch {
	case a.BuildxErr != "":
		plugins = append(plugins, map[string]any{"Name": "buildx", "Path": "/usr/libexec/docker/cli-plugins/docker-buildx", "Err": a.BuildxErr})
	case a.Buildx != "":
		plugins = append(plugins, map[string]any{"Name": "buildx", "Version": a.Buildx, "Path": "/usr/libexec/docker/cli-plugins/docker-buildx"})
	}
	info := map[string]any{
		"ServerVersion": a.Engine, "Driver": "", "DriverStatus": nil,
		"ClientInfo": map[string]any{"Version": a.Client, "Context": "default", "Plugins": plugins},
	}
	reply := dockerReply{}
	switch {
	case a.Engine == "":
		reply.Stderr, reply.Status = noEngine, 1
	case a.Classic:
		info["Driver"], info["DriverStatus"] = "overlay2", [][]string{{"Backing Filesystem", "extfs"}, {"Supports d_type", "true"}}
	default:
		info["Driver"], info["DriverStatus"] = "overlayfs", [][]string{{"driver-type", "io.containerd.snapshotter.v1"}}
	}
	reply.Stdout = encode(info)
	if a.Info != nil {
		reply = *a.Info
	}
	replies := map[string]dockerReply{infoKey(): reply}

	// Buildx prints the object of a builder, and the same object again for
	// its node.
	var list strings.Builder
	for _, builder := range a.Builders {
		node := map[string]any{"Name": builder.Name + "0", "Endpoint": "unix:///var/run/docker.sock", "Status": builder.Status}
		if len(builder.Platforms) > 0 {
			node["Platforms"] = builder.Platforms
		}
		object := map[string]any{"Name": builder.Name, "Driver": builder.Driver, "Current": builder.Current, "Dynamic": false, "Nodes": []any{node}}
		if builder.Err != "" {
			object["Err"] = builder.Err
		}
		list.WriteString(encode(object) + encode(object))
	}
	replies[buildersKey()] = dockerReply{Stdout: list.String()}
	if a.List != nil {
		replies[buildersKey()] = *a.List
	}
	return replies
}

// answer states what the stand-in for the docker program answers from
// now on.
func (s *site) answer(answers dockerAnswers) {
	s.t.Helper()
	data, err := json.Marshal(answers.replies(s.t))
	if err != nil {
		s.t.Fatalf("encode the replies of the stand-in: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(s.client, toolsFolder, dockerRepliesFile), data, 0o600); err != nil {
		s.t.Fatalf("write the replies of the stand-in: got error %v, want none", err)
	}
}

// dockerStarts returns how the stand-in for the docker program was
// started, in the order of its starts.
func (s *site) dockerStarts() []standInStart {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.client, toolsFolder, dockerStartsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.t.Fatalf("read the starts of the stand-in: got error %v, want none", err)
	}
	var starts []standInStart
	for line := range strings.Lines(string(data)) {
		var start standInStart
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			s.t.Fatalf("decode a start of the stand-in: got error %v, want none", err)
		}
		starts = append(starts, start)
	}
	return starts
}

// dockerVariables returns the names of the variables that the docker
// program may receive.
func dockerVariables() []string {
	return []string{
		"PATH", "HOME", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_HOST", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_API_VERSION",
		"BUILDX_BUILDER", "BUILDX_CONFIG",
	}
}

// onlyQueries fails the test when a start of the stand-in for the docker
// program was anything but a query that only reads, or received a
// variable that the program is not given.
func (s *site) onlyQueries() {
	s.t.Helper()
	for _, start := range s.dockerStarts() {
		if !slices.ContainsFunc(localdocker.Queries(), func(query []string) bool { return slices.Equal(query, start.Args) }) {
			s.t.Errorf("start of the docker program: got the arguments %q, want one of the queries that only read, %q", start.Args, localdocker.Queries())
		}
		for _, entry := range start.Env {
			if name, _, _ := strings.Cut(entry, "="); !slices.Contains(dockerVariables(), name) {
				s.t.Errorf("environment of the docker program: got the variable %s, want only %q", name, dockerVariables())
			}
		}
	}
}

// queriesOf returns the argument lists of starts.
func queriesOf(starts []standInStart) [][]string {
	queries := [][]string{}
	for _, start := range starts {
		queries = append(queries, start.Args)
	}
	return queries
}

// sameQueries reports whether two lists hold the same argument lists in
// the same order.
func sameQueries(a, b [][]string) bool {
	return slices.EqualFunc(a, b, func(x, y []string) bool { return slices.Equal(x, y) })
}

// Both queries, the query of the program alone, and no query.
func bothQueries() [][]string { return localdocker.Queries() }

func infoQueryOnly() [][]string {
	return [][]string{localdocker.Queries()[0]}
}
func noQuery() [][]string { return [][]string{} }

// The two checks that ask Docker: each finding states what was observed,
// what the check needs and what to do, and the docker program is started
// for exactly the queries that the finding needs.
//
// The cases cover Buildx that is too old or missing, an engine that does
// not answer, a named builder that does not exist, a builder without a
// platform of the configuration, the classic image store, a query that
// never answers and output that is not understood.
//
// Spec: OPR-024
// Spec: OPR-023
// Spec: DST-017
// Spec: DST-018
func TestDoctor_DockerFindings(t *testing.T) {
	golden := goldenFolder(t, "doctor")
	inOrderAnswers := dockerInOrder()
	configured := func(old, replacement string) map[string]string {
		if !strings.Contains(oneServerConfiguration, old) {
			t.Fatalf("configuration of the test: got no %q in it, want it", old)
		}
		return inOrder(t, strings.Replace(oneServerConfiguration, old, replacement, 1))
	}
	namedBuilder := configured("servers:\n", "build:\n  builder: remote-amd64\nservers:\n")
	onArm := configured("    user: deploy\n", "    user: deploy\n    platform: linux/arm64\n")
	severalPlatforms := inOrder(t, strings.Replace(strings.Replace(oneServerConfiguration, "servers:\n", "build:\n  platforms: [linux/amd64, linux/arm64]\nservers:\n", 1),
		"    user: deploy\n", "    user: deploy\n    platform: linux/arm64\n", 1))
	dockerFailed := map[findingID]findingResult{findingDockerClient: findingFail, findingBuilder: findingSkipped}
	dockerUnknown := map[findingID]findingResult{findingDockerClient: findingUnknown, findingBuilder: findingSkipped}

	tests := []doctorCase{
		{
			name:        "docker_in_order",
			jsonGolden:  true,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  pass     local.docker_client\n      observed:     the program <client>/tools/docker, version 29.10.2; Buildx 0.39.1; Docker Engine 29.10.2; the configuration builds the image of the service web\n",
				"  pass     local.builder\n      observed:     the builder default of the driver docker, which Buildx selects by default; it builds for linux/amd64, linux/amd64/v2, linux/arm64, linux/386; " +
					"the build is for the platform linux/amd64, and the Docker Engine uses the containerd image store, with the storage driver overlayfs\n",
			},
		},
		{
			// Docker is found and not started: the configuration needs it
			// for nothing.
			name:        "docker_that_is_not_needed",
			files:       map[string]string{"starshift.yaml": buildsElsewhere, ".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1")},
			want:        map[findingID]findingResult{findingBuilder: findingSkipped},
			wantQueries: noQuery(),
			wantStdout: []string{
				"  pass     local.docker_client\n      observed:     the program <client>/tools/docker; the configuration builds no image and delivers none through the local registry, " +
					"so Docker is not needed and the program was not started\n",
				"  skipped  local.builder\n      observed:     the check was not made: the configuration builds no image\n",
			},
		},
		{
			name:        "buildx_that_is_too_old",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Client, a.Buildx, a.Engine = "29.1.3", "0.30.1", "29.1.3" }),
			want:        dockerFailed,
			wantClass:   exit.ProblemsFound,
			jsonGolden:  true,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"  fail     local.docker_client\n      observed:     the program <client>/tools/docker, version 29.1.3; Docker Engine 29.1.3; the configuration builds the image of the service web\n" +
					"                    Buildx 0.30.1 is older than the minimum version 0.31.0\n" +
					"      expected:     Docker with Buildx 0.31.0 or later and a Docker Engine that answers, where the configuration builds an image or delivers through the local registry\n" +
					"      remediation:  install Buildx 0.31.0 or later\n",
				"  skipped  local.builder\n      observed:     the check was not made: it depends on local.docker_client, which did not pass\n",
			},
		},
		{
			name:        "buildx_that_is_missing",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Buildx = "" }),
			want:        dockerFailed,
			wantClass:   exit.ProblemsFound,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"                    Buildx is not installed: the program lists no plugin with the name buildx\n",
				"      remediation:  install the Buildx plugin of Docker, version 0.31.0 or later\n",
			},
		},
		{
			name:        "buildx_that_cannot_be_used",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.BuildxErr = "failed to fetch metadata: fork/exec: exec format error" }),
			want:        dockerFailed,
			wantClass:   exit.ProblemsFound,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"                    the Buildx plugin /usr/libexec/docker/cli-plugins/docker-buildx cannot be used: \"failed to fetch metadata: fork/exec: exec format error\"\n",
			},
		},
		{
			// A version that cannot be compared is a warning, and the
			// builder is still looked at.
			name:        "buildx_with_a_version_that_cannot_be_compared",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Buildx = "dev" }),
			want:        map[findingID]findingResult{findingDockerClient: findingWarn},
			wantQueries: bothQueries(),
			wantStdout: []string{
				"                    Buildx states the version \"dev\", which cannot be compared with the minimum version 0.31.0\n",
				"  pass     local.builder\n",
			},
		},
		{
			name:        "engine_that_does_not_answer",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Engine = "" }),
			want:        dockerFailed,
			wantClass:   exit.ProblemsFound,
			jsonGolden:  true,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"  fail     local.docker_client\n      observed:     the program <client>/tools/docker, version 29.10.2; Buildx 0.39.1; the configuration builds the image of the service web\n" +
					"                    the Docker Engine does not answer: \"failed to connect to the docker API at unix:///var/run/docker.sock; ",
				"      remediation:  start the Docker Engine of the operator machine, or give the account access to it\n",
			},
		},
		{
			// Both problems are reported in one run.
			name:        "buildx_that_is_too_old_and_engine_that_does_not_answer",
			files:       configured("image: registry.example.com/myapp/web\n", "image: myapp/web\n"),
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Buildx, a.Engine = "v0.12.0", "" }),
			want:        dockerFailed,
			wantClass:   exit.ProblemsFound,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"                    Buildx 0.12.0 is older than the minimum version 0.31.0\n                    the Docker Engine does not answer: ",
				"      remediation:  install Buildx 0.31.0 or later; start the Docker Engine of the operator machine, or give the account access to it\n",
			},
		},
		{
			// The answer could not be obtained, and the finding says why.
			name:        "docker_that_never_answers",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Info = &dockerReply{Hang: true} }),
			queryLimit:  standInQueryLimit,
			want:        dockerUnknown,
			wantClass:   exit.ProblemsFound,
			jsonGolden:  true,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"  unknown  local.docker_client\n      observed:     the program <client>/tools/docker; the configuration builds the image of the service web\n" +
					"                    the query docker info --format {{json .}} gave no result: no answer within 5s\n",
				"      remediation:  run docker info --format {{json .}} and correct what it reports, then run the checks again\n",
			},
		},
		{
			name: "docker_with_output_that_is_not_understood",
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				a.Info = &dockerReply{Stdout: "Client: Docker Engine - Community\n Version: 29.10.2\n"}
			}),
			want:        dockerUnknown,
			wantClass:   exit.ProblemsFound,
			wantQueries: infoQueryOnly(),
			wantStdout: []string{
				"                    the query docker info --format {{json .}} gave no result: the output was not understood: it begins with \"Client: Docker Engine - Community\\n Version: 29.10.2\"\n",
			},
		},
		{
			name:        "builder_that_the_configuration_names",
			files:       namedBuilder,
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Builders = append(a.Builders, remoteBuilder()) }),
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  pass     local.builder\n      observed:     the builder remote-amd64 of the driver docker-container, which build.builder names; it builds for linux/amd64, linux/arm64; ",
			},
		},
		{
			name:        "builder_that_does_not_exist",
			files:       namedBuilder,
			want:        map[findingID]findingResult{findingBuilder: findingFail},
			wantClass:   exit.ProblemsFound,
			jsonGolden:  true,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  fail     local.builder\n      observed:     build.builder names the builder remote-amd64, which does not exist; Buildx lists: default\n",
				"      remediation:  create the builder, or set build.builder to a builder that exists, or remove the key so that the builder that Buildx selects by default is used\n",
			},
		},
		{
			name:  "builder_that_cannot_be_used",
			files: namedBuilder,
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				broken := remoteBuilder()
				broken.Status, broken.Platforms, broken.Err = "", nil, "failed to find driver \"remote\""
				a.Builders = append(a.Builders, broken)
			}),
			want:        map[findingID]findingResult{findingBuilder: findingFail},
			wantClass:   exit.ProblemsFound,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"                    the builder cannot be used: \"failed to find driver \\\"remote\\\"\"\n",
			},
		},
		{
			// A builder that does not state a platform of the configuration
			// is a warning: the build may still succeed.
			name:  "builder_without_a_platform_of_the_configuration",
			files: onArm,
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				a.Builders[0].Platforms = []string{"linux/amd64", "linux/amd64/v2", "linux/386"}
			}),
			want:        map[findingID]findingResult{findingBuilder: findingWarn},
			jsonGolden:  true,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  warn     local.builder\n      observed:     the builder default of the driver docker, which Buildx selects by default; it builds for linux/amd64, linux/amd64/v2, linux/386; " +
					"the build is for the platform linux/arm64, and the Docker Engine uses the containerd image store, with the storage driver overlayfs\n" +
					"                    the builder does not state linux/arm64, for which the configuration builds: a build step that runs a program of such a platform fails\n",
				"      remediation:  use a builder that builds for linux/arm64, or install an emulator for such a platform on the machine of the builder\n",
			},
		},
		{
			name:  "builder_that_does_not_run",
			files: namedBuilder,
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				idle := remoteBuilder()
				idle.Status, idle.Platforms = "inactive", nil
				a.Builders = append(a.Builders, idle)
			}),
			want:        map[findingID]findingResult{findingBuilder: findingWarn},
			wantQueries: bothQueries(),
			wantStdout: []string{
				"                    the builder states no platform, because no node of it runs, so it is not known whether it builds for linux/amd64\n",
				"      remediation:  start the builder, then run the checks again\n",
			},
		},
		{
			name:        "no_builder_selected_by_default",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Builders[0].Current = false }),
			want:        map[findingID]findingResult{findingBuilder: findingUnknown},
			wantClass:   exit.ProblemsFound,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  unknown  local.builder\n      observed:     the configuration names no builder, and Buildx marks none as the one that it selects by default; Buildx lists: default\n",
			},
		},
		{
			name: "builders_that_cannot_be_read",
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				a.List = &dockerReply{Stdout: "NAME/NODE DRIVER/ENDPOINT STATUS\ndefault* docker\n"}
			}),
			want:        map[findingID]findingResult{findingBuilder: findingUnknown},
			wantClass:   exit.ProblemsFound,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"  unknown  local.builder\n      observed:     the query docker buildx ls --format {{json .}} gave no result: the output was not understood: it begins with \"NAME/NODE DRIVER/ENDPOINT STATUS\\ndefault* docker\"\n",
				"      remediation:  run docker buildx ls --format {{json .}} and correct what it reports, then run the checks again\n",
			},
		},
		{
			name:        "builders_that_are_never_listed",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.List = &dockerReply{Hang: true} }),
			queryLimit:  standInQueryLimit,
			want:        map[findingID]findingResult{findingBuilder: findingUnknown},
			wantClass:   exit.ProblemsFound,
			wantQueries: bothQueries(),
			wantStdout:  []string{"the query docker buildx ls --format {{json .}} gave no result: no answer within 5s\n"},
		},
		{
			name:        "build_for_several_platforms",
			files:       severalPlatforms,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"; the build is for the platforms linux/amd64 and linux/arm64, and the Docker Engine uses the containerd image store, with the storage driver overlayfs\n",
			},
		},
		{
			// The engine was not given the containerd image store, which an
			// engine keeps that was installed before version 29.
			name:        "build_for_several_platforms_with_the_classic_image_store",
			files:       severalPlatforms,
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Classic = true }),
			want:        map[findingID]findingResult{findingBuilder: findingFail},
			wantClass:   exit.ProblemsFound,
			jsonGolden:  true,
			wantQueries: bothQueries(),
			wantStdout: []string{
				"                    the build is for the platforms linux/amd64 and linux/arm64, which needs the containerd image store; " +
					"the Docker Engine uses the classic image store, with the storage driver overlay2\n",
				"      remediation:  switch the containerd image store of the Docker Engine on, or build for one platform\n",
			},
		},
		{
			// One platform needs no particular image store.
			name:        "build_for_one_platform_with_the_classic_image_store",
			docker:      inOrderAnswers.changed(func(a *dockerAnswers) { a.Classic = true }),
			wantQueries: bothQueries(),
			wantStdout: []string{
				"; the build is for the platform linux/amd64, and the Docker Engine uses the classic image store, with the storage driver overlay2\n",
			},
		},
		{
			// A named builder does not replace the containerd image store.
			name: "named_builder_and_the_classic_image_store",
			files: inOrder(t, strings.Replace(strings.Replace(oneServerConfiguration, "servers:\n", "build:\n  builder: remote-amd64\n  platforms: [linux/amd64, linux/arm64]\nservers:\n", 1),
				"    user: deploy\n", "    user: deploy\n    platform: linux/arm64\n", 1)),
			docker: inOrderAnswers.changed(func(a *dockerAnswers) {
				a.Classic = true
				a.Builders = append(a.Builders, remoteBuilder())
			}),
			want:        map[findingID]findingResult{findingBuilder: findingFail},
			wantClass:   exit.ProblemsFound,
			wantQueries: bothQueries(),
			wantStdout:  []string{"  fail     local.builder\n      observed:     the builder remote-amd64 of the driver docker-container, which build.builder names; "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Every start of the docker program by doctor has exactly the argument
// list of a query that only reads, in the order of the checks, and the
// program receives the search path with its absolute entries, the home
// directory and the variables that select the configuration of Docker,
// and nothing else of the environment of starshift. The file tree of the
// site is the same before and after.
//
// Spec: OPR-023
// Spec: SEC-014
// Spec: SEC-015
func TestDoctor_StartsOfDocker(t *testing.T) {
	s := newDoctorSite(t, inOrder(t, declaredCommands))
	// The project folder holds a program with the name, which a relative
	// entry of the search path would find first.
	s.install(s.project, programDocker)
	absolute := s.env["PATH"]
	s.env["PATH"] = "." + string(os.PathListSeparator) + string(os.PathListSeparator) + absolute
	env := map[string]string{
		"DOCKER_HOST":       "unix:///run/user/1000/docker.sock",
		"DOCKER_CONFIG":     filepath.Join(s.home, "docker"),
		"BUILDX_BUILDER":    "default",
		"SSH_AUTH_SOCK":     filepath.Join(s.home, "agent.socket"),
		"STARSHIFT_VERSION": "1.2.3",
		"API_TOKEN":         "value-of-the-token",
	}
	before := s.tree()
	got := s.run(invocation{args: []string{"doctor"}, env: env})
	if got.class != exit.Success {
		t.Fatalf("doctor: got the exit class %d, standard output %q and standard error %q, want 0", got.class, got.stdout, got.stderr)
	}
	wantEnv := []string{
		"PATH=" + absolute,
		"HOME=" + s.home,
		"DOCKER_CONFIG=" + filepath.Join(s.home, "docker"),
		"DOCKER_HOST=unix:///run/user/1000/docker.sock",
		"BUILDX_BUILDER=default",
	}
	want := [][]string{
		{"info", "--format", "{{json .}}"},
		{"buildx", "ls", "--format", "{{json .}}"},
	}
	starts := s.dockerStarts()
	if len(starts) != len(want) {
		t.Fatalf("starts of the docker program: got %+v, want %d", starts, len(want))
	}
	for i, start := range starts {
		if !slices.Equal(start.Args, want[i]) || !slices.Equal(start.Env, wantEnv) {
			t.Errorf("start %d of the docker program:\n got the arguments %q and the environment %q\nwant %q and %q", i, start.Args, start.Env, want[i], wantEnv)
		}
	}
	// The program of the project folder was not started: it would have
	// recorded its start beside itself.
	if _, err := os.Lstat(filepath.Join(s.project, dockerStartsFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("program of the project folder: got the file of its starts (error %v), want no start of a program that only a relative entry holds", err)
	}
	// No hook and no command of a secret ran, and no file changed.
	if markers, err := filepath.Glob(filepath.Join(s.project, "marker-*")); err != nil || len(markers) > 0 {
		t.Errorf("marker files: got %q and the error %v, want none: no command of the configuration runs", markers, err)
	}
	s.contactedNothing()
	if after := s.tree(); after != before {
		t.Errorf("files after the run:\n got %s\nwant them unchanged, %s", after, before)
	}
}

// A signal ends doctor at once while the docker program has not
// answered: the exit class is the one of the signal, nothing is reported
// as a result, and the program is ended.
//
// Spec: CLI-032
func TestDoctor_SignalWhileDockerIsAsked(t *testing.T) {
	tests := []struct {
		name      string
		answers   *dockerAnswers
		signal    os.Signal
		wantClass exit.Class
	}{
		{
			name:      "interrupt_during_the_query_of_the_program",
			answers:   dockerInOrder().changed(func(a *dockerAnswers) { a.Info = &dockerReply{Hang: true} }),
			signal:    os.Interrupt,
			wantClass: exit.Interrupted,
		},
		{
			name:      "termination_during_the_query_of_the_builders",
			answers:   dockerInOrder().changed(func(a *dockerAnswers) { a.List = &dockerReply{Hang: true} }),
			signal:    syscall.SIGTERM,
			wantClass: exit.Terminated,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newDoctorSite(t, inOrder(t, oneServerConfiguration))
			s.answer(*tt.answers)
			got := s.run(invocation{args: []string{"doctor"}, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{tt.signal}}})
			if got.class != tt.wantClass || codeOf(got.err) != string(exit.InterruptedSignal) {
				t.Errorf("got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), tt.wantClass, exit.InterruptedSignal)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want no result of a run that was ended", got.stdout)
			}
			// The run of the site has waited for the stand-in: no process
			// is left behind.
			s.contactedNothing()
		})
	}
}
