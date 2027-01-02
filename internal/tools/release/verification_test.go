package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// repositoryRoot is the root of the repository, seen from this package.
const repositoryRoot = "../../.."

// releaseWorkflow is the release workflow, relative to the root.
const releaseWorkflow = ".github/workflows/release.yml"

// readRepositoryFile returns the content of a file of the repository.
func readRepositoryFile(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repositoryRoot, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	return string(content)
}

// workflowJob is what the check of the states reads of a job of a
// workflow.
type workflowJob struct {
	Needs    any    `yaml:"needs"`
	RunsOn   any    `yaml:"runs-on"`
	Uses     string `yaml:"uses"`
	Strategy struct {
		Matrix map[string]any `yaml:"matrix"`
	} `yaml:"strategy"`
}

// names returns the names of a value that is one name or a list of names.
func names(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// runners returns the runner labels of a job: its label, or the values of
// "runner" in its matrix.
func (j workflowJob) runners() []string {
	label, _ := j.RunsOn.(string)
	if !strings.Contains(label, "matrix.runner") {
		return names(j.RunsOn)
	}
	out := names(j.Strategy.Matrix["runner"])
	if include, ok := j.Strategy.Matrix["include"].([]any); ok {
		for _, entry := range include {
			if m, ok := entry.(map[string]any); ok {
				out = append(out, names(m["runner"])...)
			}
		}
	}
	return out
}

// checkStates returns every state of tier that the release workflow in
// text does not establish before a release is published. A state other
// than "not verified" needs its jobs, each of which the job "publish"
// needs, directly or through other jobs, and runs on the named runner; a
// server is verified on a host only through a job that calls the host
// suite, and in a container userspace only through one that calls the
// container suite (DST-019). A platform that is not verified names no job.
func checkStates(text string, tier []tierPlatform) ([]string, error) {
	var workflow struct {
		Jobs map[string]workflowJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(text), &workflow); err != nil {
		return nil, err
	}
	gate := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if gate[name] {
			return
		}
		gate[name] = true
		for _, need := range names(workflow.Jobs[name].Needs) {
			visit(need)
		}
	}
	visit("publish")

	var problems []string
	for _, p := range tier {
		label := fmt.Sprintf("%s %s on %s", p.machine, p.name, p.arch)
		if p.state == notVerified {
			if len(p.evidence) > 0 {
				problems = append(problems, fmt.Sprintf("%s is not verified and names jobs", label))
			}
			continue
		}
		if len(p.evidence) == 0 {
			problems = append(problems, fmt.Sprintf("%s is %s and names no job", label, p.state))
		}
		hostSuite, containerSuite := false, false
		for _, run := range p.evidence {
			job, found := workflow.Jobs[run.job]
			switch {
			case !found:
				problems = append(problems, fmt.Sprintf("%s rests on the job %s, which the workflow does not have", label, run.job))
				continue
			case !gate[run.job]:
				problems = append(problems, fmt.Sprintf("%s rests on the job %s, which the job publish does not need", label, run.job))
			case run.runner != "" && !slices.Contains(job.runners(), run.runner):
				problems = append(problems, fmt.Sprintf("%s rests on the job %s on %s, which runs on %v", label, run.job, run.runner, job.runners()))
			}
			hostSuite = hostSuite || strings.Contains(job.Uses, "host-suite.yml")
			containerSuite = containerSuite || strings.Contains(job.Uses, "container-suite")
		}
		if p.machine == server {
			switch {
			case p.state == onHost && !hostSuite:
				problems = append(problems, fmt.Sprintf("%s is %s, and no job of the host suite passes for a release", label, p.state))
			case p.state == inContainer && !containerSuite:
				problems = append(problems, fmt.Sprintf("%s is %s, and no job of the container suite passes for a release", label, p.state))
			}
		}
	}
	return problems, nil
}

// Every platform of Tier 1 of servers (DST-019) and of the operator
// machine (DST-020) has exactly one entry, with one of the three states.
//
// Spec: DST-019, DST-020
func TestTier1_HoldsEveryPlatformOnce(t *testing.T) {
	want := []string{
		"Server Debian 13 amd64", "Server Debian 13 arm64",
		"Server Ubuntu 24.04 LTS amd64", "Server Ubuntu 24.04 LTS arm64",
		"Server Ubuntu 26.04 LTS amd64", "Server Ubuntu 26.04 LTS arm64",
		"Operator machine Ubuntu 26.04 LTS amd64", "Operator machine Ubuntu 26.04 LTS arm64",
		"Operator machine macOS arm64",
		"Operator machine Debian amd64", "Operator machine Debian arm64",
		"Operator machine Fedora amd64", "Operator machine Fedora arm64",
		"Operator machine AlmaLinux amd64", "Operator machine AlmaLinux arm64",
		"Operator machine Arch Linux amd64",
	}
	var got []string
	for _, p := range tier1() {
		name, _, _ := strings.Cut(p.name, ",")
		got = append(got, p.machine+" "+name+" "+p.arch)
		if !slices.Contains([]verification{onHost, inContainer, notVerified}, p.state) {
			t.Errorf("%s %s on %s: got the state %q, want one of the three states", p.machine, p.name, p.arch, p.state)
		}
		if p.note == "" {
			t.Errorf("%s %s on %s: got no note, want what runs for it", p.machine, p.name, p.arch)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("platforms of Tier 1: got %q, want %q", got, want)
	}
}

// The state of each platform of Tier 1 is one that the release workflow
// establishes before it publishes a release: no server is verified while
// neither suite runs for a release, and every job that a state rests on is
// needed by the job that publishes.
//
// Spec: DST-019, DST-020, DST-040
func TestTier1_StatesRestOnTheReleaseWorkflow(t *testing.T) {
	problems, err := checkStates(readRepositoryFile(t, releaseWorkflow), tier1())
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", releaseWorkflow, err)
	}
	for _, problem := range problems {
		t.Errorf("%s: %s", releaseWorkflow, problem)
	}
}

// Spec: DST-019, DST-020
func TestCheckStates(t *testing.T) {
	const workflow = `jobs:
  checks:
    runs-on: ${{ matrix.runner }}
    strategy:
      matrix:
        runner: [ubuntu-latest, macos-latest]
  verify:
    runs-on: ${{ matrix.runner }}
    strategy:
      matrix:
        include:
          - runner: ubuntu-26.04-arm
  host:
    uses: ./.github/workflows/host-suite.yml
  lonely:
    runs-on: ubuntu-latest
  sign:
    needs: [checks, host]
  publish:
    needs: [sign, verify]
`
	tests := []struct {
		name     string
		platform tierPlatform
		want     string
	}{
		{name: "not_verified", platform: tierPlatform{machine: server, state: notVerified}},
		{name: "not_verified_with_a_job", platform: tierPlatform{machine: server, state: notVerified, evidence: []jobRun{{"checks", "ubuntu-latest"}}}, want: "is not verified and names jobs"},
		{name: "operator_on_a_host", platform: tierPlatform{machine: operator, state: onHost, evidence: []jobRun{{"checks", "macos-latest"}}}},
		{name: "runner_of_an_include", platform: tierPlatform{machine: operator, state: onHost, evidence: []jobRun{{"verify", "ubuntu-26.04-arm"}}}},
		{name: "no_job", platform: tierPlatform{machine: operator, state: onHost}, want: "names no job"},
		{name: "missing_job", platform: tierPlatform{machine: operator, state: onHost, evidence: []jobRun{{"integration", "ubuntu-latest"}}}, want: "which the workflow does not have"},
		{name: "outside_the_gate", platform: tierPlatform{machine: operator, state: onHost, evidence: []jobRun{{"lonely", "ubuntu-latest"}}}, want: "which the job publish does not need"},
		{name: "other_runner", platform: tierPlatform{machine: operator, state: onHost, evidence: []jobRun{{"checks", "ubuntu-26.04-arm"}}}, want: "which runs on"},
		{name: "server_on_a_host", platform: tierPlatform{machine: server, state: onHost, evidence: []jobRun{{"host", ""}}}},
		{name: "server_without_the_host_suite", platform: tierPlatform{machine: server, state: onHost, evidence: []jobRun{{"checks", "ubuntu-latest"}}}, want: "no job of the host suite passes"},
		{name: "server_without_the_container_suite", platform: tierPlatform{machine: server, state: inContainer, evidence: []jobRun{{"host", ""}}}, want: "no job of the container suite passes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			problems, err := checkStates(workflow, []tierPlatform{test.platform})
			if err != nil {
				t.Fatalf("checkStates: got error %v, want none", err)
			}
			got := strings.Join(problems, "\n")
			if test.want == "" && got != "" || test.want != "" && !strings.Contains(got, test.want) {
				t.Errorf("problems: got %q, want %q", got, test.want)
			}
		})
	}
}
