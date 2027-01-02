package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// What the tests of doctor share. Every program that a check looks for
// is a stand-in in a folder of the test, and every folder that a check
// looks at lies below the temporary directory of the test. The stand-in
// for the docker program answers the queries of the checks from a file of
// the test and records every start. The stand-in for Git only records
// that it was started, which no test expects.

const (
	// standInStartedSuffix ends the name of the file in which the stand-in
	// for Git records its starts.
	standInStartedSuffix = ".started"
	// toolsFolder is the folder of the stand-ins for the programs of
	// Docker and Git, below the folder of the stand-in for the client.
	toolsFolder = "tools"
	// shellFolder is the folder of the stand-in for the shell of the
	// operator machine, below the folder of the stand-in for the client.
	// It is no entry of PATH, so nothing finds the stand-in by its name.
	shellFolder = "shell"
	// programShell is the name of the stand-in for the shell.
	programShell = "sh"
)

// standInStarted acts as a program that a check looks for and that
// nothing may start: it records its start beside itself and fails.
func standInStarted(name string) {
	file := filepath.Join(filepath.Dir(os.Args[0]), name+standInStartedSuffix)
	if err := os.WriteFile(file, []byte(strings.Join(os.Args[1:], " ")+"\n"), 0o600); err != nil { //nolint:gosec // The file lies beside the stand-in, in a temporary directory of the test.
		panic(err)
	}
	syscall.Exit(1)
}

// buildsElsewhere is a valid configuration whose image is built
// elsewhere and pulled from a registry: starshift builds nothing.
const buildsElsewhere = `version: 1
project: myapp
image: registry.example.com/myapp/web
build: false
servers:
  web1:
    host: 192.0.2.11
    user: deploy
services:
  web:
    port: 8080
`

// declaredCommands is a valid configuration with a hook entry at every
// hook point and a secret with a command source, each of which would
// create a marker file, and with a secret that a service uses.
const declaredCommands = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web1:
    host: 192.0.2.11
    user: deploy
    identity:
      secret: deploy_key
secrets:
  deploy_key:
    command: touch marker-identity
  db_password:
    command: touch marker-secret
services:
  web:
    port: 8080
    secrets:
      - db_password
hooks:
  pre-build: [touch marker-pre-build]
  post-build: [touch marker-post-build]
  pre-deploy: [touch marker-pre-deploy]
  pre-switch: [touch marker-pre-switch]
  pre-batch: [touch marker-pre-batch]
  post-batch: [touch marker-post-batch]
  post-deploy: [touch marker-post-deploy]
  on-failure: [touch marker-on-failure]
  finally: [touch marker-finally]
`

// inOrder returns the files of a project for which every check passes on
// a doctor site: the configuration with the one server web1, the host
// key of that server in the project file, and the folder of Git.
func inOrder(t *testing.T, configuration string) map[string]string {
	t.Helper()
	return map[string]string{
		"starshift.yaml":         configuration,
		".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1"),
		".git/HEAD":              "ref: refs/heads/main\n",
	}
}

// newDoctorSite creates a site for doctor: the stand-in for the client,
// the stand-ins for the programs of Docker and Git in a folder of their
// own, and the state directory of the user below the home directory of
// the test. The stand-in for the docker program answers as on a machine
// on which a build has what it needs.
func newDoctorSite(t *testing.T, files map[string]string) *site {
	t.Helper()
	s := newSite(t, files, nil)
	tools := filepath.Join(s.client, toolsFolder)
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatalf("create the folder of the programs: got error %v, want none", err)
	}
	for _, program := range []string{programDocker, programGit} {
		s.install(tools, program)
	}
	if err := os.Mkdir(filepath.Dir(s.shell()), 0o700); err != nil {
		t.Fatalf("create the folder of the shell: got error %v, want none", err)
	}
	s.install(filepath.Dir(s.shell()), programShell)
	s.answer(dockerInOrder())
	s.env["PATH"] = s.client + string(os.PathListSeparator) + tools
	s.env["XDG_STATE_HOME"] = filepath.Join(s.home, "state")
	return s
}

// shell returns the path of the stand-in for the shell of the operator
// machine, which the checks of a doctor site look at in place of the
// shell of the machine that runs the test.
func (s *site) shell() string {
	return filepath.Join(s.client, shellFolder, programShell)
}

// install places a stand-in under the name of a program in a folder.
func (s *site) install(folder, program string) {
	s.t.Helper()
	binary, err := os.Executable()
	if err != nil {
		s.t.Fatalf("find the test binary: got error %v, want none", err)
	}
	if err := os.Symlink(binary, filepath.Join(folder, program)); err != nil {
		s.t.Fatalf("place the stand-in for %s: got error %v, want none", program, err)
	}
}

// withoutShell removes the stand-in for the shell of the operator
// machine.
func (s *site) withoutShell() {
	s.t.Helper()
	if err := os.Remove(s.shell()); err != nil {
		s.t.Fatalf("remove the stand-in for the shell: got error %v, want none", err)
	}
}

// withoutProgram removes the stand-in for a program of Docker or Git.
func (s *site) withoutProgram(program string) {
	s.t.Helper()
	if err := os.Remove(filepath.Join(s.client, toolsFolder, program)); err != nil {
		s.t.Fatalf("remove the stand-in for %s: got error %v, want none", program, err)
	}
}

// tree returns the names, the modes and the sizes of everything below
// the folders of the site that an invocation could change, without the
// records of the stand-ins.
func (s *site) tree() string {
	s.t.Helper()
	var b strings.Builder
	for _, folder := range []string{s.project, s.home, s.runtime, s.temporary, s.system} {
		err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			size := info.Size()
			if info.IsDir() {
				size = 0
			}
			b.WriteString(path + " " + info.Mode().String() + " " + info.ModTime().String() + " " + strings.Repeat("#", int(min(size, 1))) + "\n")
			return nil
		})
		if err != nil {
			s.t.Fatalf("walk %s: got error %v, want none", folder, err)
		}
	}
	return b.String()
}

// contactedNothing fails the test when an invocation started the client
// for anything but its version, started the docker program for anything
// but a query that only reads, or started Git.
func (s *site) contactedNothing() {
	s.t.Helper()
	if starts := s.allStarts(); len(starts) > 0 {
		s.t.Errorf("starts of the client besides -V: got %+v, want none: doctor contacts no server", starts)
	}
	s.onlyQueries()
	started, err := filepath.Glob(filepath.Join(s.client, "*", "*"+standInStartedSuffix))
	if err != nil {
		s.t.Fatalf("list the records of the stand-ins: got error %v, want none", err)
	}
	if len(started) > 0 {
		s.t.Errorf("programs started: got %q, want none: doctor starts the OpenSSH client and the docker program only", started)
	}
}

// findingLine matches the first line of a finding in the text form: its
// result and its identifier.
func findingLine() *regexp.Regexp {
	return regexp.MustCompile(`(?m)^  (pass|warn|fail|skipped|unknown) +([a-z_]+\.[a-z_]+)$`)
}

// resultsOf returns the result of each finding of a text form, by its
// identifier, and the identifiers in their order.
func resultsOf(stdout string) (map[findingID]findingResult, []findingID) {
	results := map[findingID]findingResult{}
	var order []findingID
	for _, match := range findingLine().FindAllStringSubmatch(stdout, -1) {
		results[findingID(match[2])] = findingResult(match[1])
		order = append(order, findingID(match[2]))
	}
	return results, order
}

// localChecks returns the identifiers of the checks that need no server,
// in the order of the table of OPR-024.
func localChecks() []findingID {
	return []findingID{
		findingConfigFound, findingConfigValid, findingConfigReferences, findingToolVersion, findingRouteConflicts,
		findingHookFiles, findingSecretSources, findingShell, findingClientMissing, findingClientUnsupported, findingKnownServers,
		findingDockerClient, findingBuilder, findingGit, findingLogDirectory, findingVariables,
	}
}

// doctorCase is one run of doctor on a site of its own.
type doctorCase struct {
	name string
	// files holds the files of the project. Without them the project is
	// the one of inOrder with oneServerConfiguration.
	files map[string]string
	// prepare changes the site before the run.
	prepare func(t *testing.T, s *site)
	// args holds the command line, "doctor" when it is empty, and env
	// variables besides those of the site.
	args []string
	env  map[string]string
	// want holds the result of each check that does not pass. Every
	// other check passes.
	want      map[findingID]findingResult
	wantClass exit.Class
	// wantStdout holds texts that standard output shows, and
	// notStdout texts that it does not show.
	wantStdout []string
	notStdout  []string
	// jsonGolden compares the JSON form with a golden file as well.
	jsonGolden bool
	// docker holds what the stand-in for the docker program answers.
	// Without it the stand-in answers as dockerInOrder states.
	docker *dockerAnswers
	// queryLimit is the time that a query of the docker program has for
	// its answer, the default when it is zero.
	queryLimit time.Duration
	// wantQueries holds the argument lists of the starts of the docker
	// program in one run, in their order. Without it the starts are only
	// checked for being queries that only read.
	wantQueries [][]string
}

// run runs the case with text output and with JSON output. It compares
// the text form with its golden file, and checks the results of the
// checks, the exit class, the error of a run with a blocking finding,
// the document, and that the run contacted no server, started the docker
// program for nothing but its queries, started no other program and
// changed no file.
func (c doctorCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	files := c.files
	if files == nil {
		files = inOrder(t, oneServerConfiguration)
	}
	s := newDoctorSite(t, files)
	if c.docker != nil {
		s.answer(*c.docker)
	}
	if c.prepare != nil {
		c.prepare(t, s)
	}
	args := c.args
	if len(args) == 0 {
		args = []string{commandDoctor}
	}
	before := s.tree()
	in := invocation{args: args, env: c.env, queryLimit: c.queryLimit, shell: s.shell()}
	got := s.run(in)
	golden.check(t, c.name+".golden", s.transcript(in, got))

	if got.class != c.wantClass {
		t.Errorf("exit class: got %d, want %d", got.class, c.wantClass)
	}
	results, order := resultsOf(got.stdout)
	if !slices.Equal(order, localChecks()) {
		t.Errorf("findings:\n got %q\nwant one for each check, in the order of the requirement, %q", order, localChecks())
	}
	counts := map[findingResult]int{}
	blocking := 0
	for _, id := range localChecks() {
		want, differs := c.want[id]
		if !differs {
			want = findingPass
		}
		if results[id] != want {
			t.Errorf("result of %s: got %q, want %q", id, results[id], want)
		}
		counts[results[id]]++
		if want == findingFail || want == findingUnknown {
			blocking++
		}
	}
	for id := range c.want {
		if !slices.Contains(localChecks(), id) {
			t.Errorf("check %s of the test: got an identifier that is none of the requirement", id)
		}
	}
	var parts []string
	for _, result := range findingResults() {
		parts = append(parts, strconv.Itoa(counts[result])+" "+string(result))
	}
	if summary := "Results: " + strings.Join(parts, ", ") + ".\n"; !strings.HasSuffix(got.stdout, summary) {
		t.Errorf("standard output: got %q, want it to end with the count per result, %q", got.stdout, summary)
	}
	for _, text := range c.wantStdout {
		// A text names the folder of the stand-ins as a golden file does.
		text = strings.ReplaceAll(text, "<client>", s.client)
		if !strings.Contains(got.stdout, text) {
			t.Errorf("standard output: got %q, want it to hold %q", got.stdout, text)
		}
	}
	for _, text := range c.notStdout {
		if strings.Contains(got.stdout+got.stderr, text) {
			t.Errorf("output: got %q and %q, want neither to hold %q", got.stdout, got.stderr, text)
		}
	}
	switch code := codeOf(got.err); {
	case blocking == 0 && (got.err != nil || got.stderr != ""):
		t.Errorf("run without a blocking finding: got the error %v and standard error %q, want neither", got.err, got.stderr)
	case blocking > 0 && (code != string(exit.FindingsBlocking) || got.class != exit.ProblemsFound):
		t.Errorf("run with %d blocking findings: got the code %q and the exit class %d, want %s and 7", blocking, code, got.class, exit.FindingsBlocking)
	case blocking > 0 && !strings.Contains(got.stderr, "Error: the checks found "+counted(blocking, "blocking finding")+" (findings.blocking)\n"):
		t.Errorf("standard error: got %q, want the error that counts %d blocking findings", got.stderr, blocking)
	}

	if c.wantQueries != nil {
		if queries := queriesOf(s.dockerStarts()); !sameQueries(queries, c.wantQueries) {
			t.Errorf("starts of the docker program:\n got %q\nwant %q", queries, c.wantQueries)
		}
	}

	// The JSON form holds the same findings.
	asJSON := invocation{args: slices.Concat(args, []string{"--output", "json"}), env: c.env, queryLimit: c.queryLimit, shell: s.shell()}
	document := s.run(asJSON)
	if c.jsonGolden {
		golden.check(t, c.name+".json.golden", s.transcript(asJSON, document))
	}
	if document.class != got.class || document.stderr != got.stderr {
		t.Errorf("JSON output: got the exit class %d and standard error %q, want those of text output, %d and %q", document.class, document.stderr, got.class, got.stderr)
	}
	doc := decode(t, document.stdout)
	if doc["schema"] != string(schemaDoctor) || doc["command"] != commandDoctor || doc["exit_class"] != float64(got.class) {
		t.Errorf("document: got the schema %v, the command %v and the exit class %v, want %s, %s and %d", doc["schema"], doc["command"], doc["exit_class"], schemaDoctor, commandDoctor, got.class)
	}
	entries, _ := doc["findings"].([]any)
	if len(entries) != len(localChecks()) {
		t.Fatalf("findings of the document: got %d, want %d", len(entries), len(localChecks()))
	}
	for i, id := range localChecks() {
		entry, _ := entries[i].(map[string]any)
		wantSeverity := severityOf(results[id])
		if entry["id"] != string(id) || entry["result"] != string(results[id]) || entry["severity"] != string(wantSeverity) {
			t.Errorf("finding %d of the document: got %v, %v and %v, want %s, %s and %s", i, entry["id"], entry["result"], entry["severity"], id, results[id], wantSeverity)
		}
		observed, _ := entry["observed"].(string)
		expected, _ := entry["expected"].(string)
		if observed == "" || expected == "" {
			t.Errorf("finding %s of the document: got observed %q and expected %q, want both", id, observed, expected)
		}
		for _, line := range strings.Split(observed, "\n") {
			if !strings.Contains(got.stdout, line+"\n") {
				t.Errorf("finding %s: got the line %q of observed in the document and not in the text form, want the same content in both", id, line)
			}
		}
		if remediation, _ := entry["remediation"].(string); results[id] != findingPass && results[id] != findingSkipped && remediation == "" {
			t.Errorf("finding %s with the result %s: got no remediation, want one", id, results[id])
		}
		// Case OPR-023-11: nothing is to be done for a check that was
		// skipped or that passed, and the member is null, not absent. The
		// one pass whose fact can call for an action is the one that
		// names variables which are not recognised.
		idle := results[id] == findingSkipped || results[id] == findingPass && id != findingVariables
		if remediation, held := entry["remediation"]; idle && (!held || remediation != nil) {
			t.Errorf("finding %s with the result %s: got the remediation %v, want the member with the value null", id, results[id], remediation)
		}
		scope, _ := entry["scope"].(map[string]any)
		if server, service := scope["server"], scope["service"]; len(scope) != 2 || server != nil || service != nil {
			t.Errorf("scope of %s: got %v, want server and service null for a local check", id, entry["scope"])
		}
	}

	// The second run started the docker program as the first did.
	if c.wantQueries != nil {
		if queries, want := queriesOf(s.dockerStarts()), slices.Concat(c.wantQueries, c.wantQueries); !sameQueries(queries, want) {
			t.Errorf("starts of the docker program in both runs:\n got %q\nwant %q", queries, want)
		}
	}
	s.contactedNothing()
	if after := s.tree(); after != before {
		t.Errorf("files after the runs:\n got %s\nwant them unchanged, %s", after, before)
	}
}

// Case OPR-023-1: with a valid configuration and every prerequisite,
// every local check passes and the exit class is 0. The run needs no
// network: it starts the client for its version and the docker program
// for its two queries, and nothing else.
//
// Case OPR-024-8: the configuration builds an image, Git is installed,
// and it is not started. Case OPR-023-10: no file below the project
// folder, the home directory and the directory of the local log files is
// created or changed. Every run of a case checks both.
//
// Spec: OPR-023
// Spec: OPR-024
// Spec: CLI-016
func TestDoctor_EverythingInOrder(t *testing.T) {
	golden := goldenFolder(t, "doctor")
	tests := []doctorCase{
		{
			name:       "everything_in_order",
			jsonGolden: true,
			wantStdout: []string{
				"Local checks:\n  pass     local.config_found\n      observed:     the configuration file starshift.yaml\n",
				"OpenSSH 9.9\n",
				"a host key is recorded for every server that was checked: 1 server\n",
			},
		},
		{
			// A configuration that is named with --config, and an
			// environment that is named with --environment.
			name: "named_configuration_and_environment",
			files: map[string]string{
				"deploy/app.yaml":               strings.Replace(validConfiguration, "host: 192.0.2.10\n", "host: 192.0.2.10\n    user: deploy\n", 1),
				"deploy/.starshift/known_hosts": knownHostsLine("192.0.2.10", hostKey(t, 1), "web-1"),
				".git/HEAD":                     "ref: refs/heads/main\n",
			},
			args:       []string{"doctor", "--config", "deploy/app.yaml", "--environment", "staging"},
			wantStdout: []string{"deploy/app.yaml is valid for the environment staging of the project myapp\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Each check that fails alone: its finding has the result, the wording
// and the remediation of the requirement, every other check passes or is
// skipped where it depends on it, and the exit class follows from the
// blocking findings.
//
// Cases OPR-023-2, OPR-023-4, OPR-023-8, OPR-024-1, OPR-024-2, OPR-024-4,
// OPR-024-5 to OPR-024-7 and OPR-024-9 to OPR-024-12.
//
// Spec: OPR-023
// Spec: OPR-024
// Spec: CLI-028
// Spec: CLI-029
// Spec: HST-009
// Spec: SEC-014
// Spec: DST-017
func TestDoctor_Findings(t *testing.T) {
	golden := goldenFolder(t, "doctor")
	withConfiguration := func(configuration string) map[string]string { return inOrder(t, configuration) }
	replaced := func(old, replacement string) map[string]string {
		if !strings.Contains(oneServerConfiguration, old) {
			t.Fatalf("configuration of the test: got no %q in it, want it", old)
		}
		return withConfiguration(strings.Replace(oneServerConfiguration, old, replacement, 1))
	}
	dependents := func(on findingResult, ids ...findingID) map[findingID]findingResult {
		results := map[findingID]findingResult{}
		for _, id := range ids {
			results[id] = on
		}
		return results
	}
	needConfiguration := []findingID{
		findingConfigReferences, findingToolVersion, findingRouteConflicts, findingHookFiles, findingSecretSources,
		findingShell, findingKnownServers, findingDockerClient, findingBuilder, findingGit,
	}
	with := func(results map[findingID]findingResult, id findingID, result findingResult) map[findingID]findingResult {
		results = maps.Clone(results)
		results[id] = result
		return results
	}

	tests := []doctorCase{
		{
			// Case OPR-023-2.
			name:      "client_that_is_missing",
			prepare:   func(_ *testing.T, s *site) { s.withoutClient() },
			want:      map[findingID]findingResult{findingClientMissing: findingFail, findingClientUnsupported: findingSkipped},
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     ssh.client_missing\n      observed:     no absolute entry of PATH holds an executable file named ssh; relative and empty entries of PATH are not searched\n" +
					"      expected:     the program ssh in an absolute entry of PATH\n" +
					"      remediation:  install the OpenSSH client, version 8.9 or later, or add its folder to PATH\n",
				"  skipped  ssh.client_unsupported\n      observed:     the check was not made: it depends on ssh.client_missing, which did not pass\n",
			},
		},
		{
			name: "client_that_is_too_old",
			prepare: func(_ *testing.T, s *site) {
				s.behave(standInBehaviour{Version: "OpenSSH_8.4p1 Debian-5, OpenSSL 1.1.1n  15 Mar 2022\n"})
			},
			want:      map[findingID]findingResult{findingClientUnsupported: findingFail},
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"/ssh\" reports OpenSSH 8.4\n      expected:     the OpenSSH client, version 8.9 or later\n" +
					"      remediation:  install the OpenSSH client, version 8.9 or later, and place its folder first in PATH\n",
			},
		},
		{
			name:       "client_that_is_another_program",
			prepare:    func(_ *testing.T, s *site) { s.behave(standInBehaviour{Version: "Dropbear v2024.85\n"}) },
			want:       map[findingID]findingResult{findingClientUnsupported: findingFail},
			wantClass:  exit.ProblemsFound,
			wantStdout: []string{"-V printed \"Dropbear v2024.85\", which names no version of OpenSSH\n"},
		},
		{
			// Case SEC-014-2, for doctor: the project folder holds a
			// program with the name of the client, and no absolute entry
			// of PATH does. The program is not started.
			name: "client_found_only_through_a_relative_entry",
			prepare: func(_ *testing.T, s *site) {
				s.withoutClient()
				s.install(s.project, clientProgram)
				s.env["PATH"] = "." + string(os.PathListSeparator) + string(os.PathListSeparator) + filepath.Join(s.client, toolsFolder)
			},
			want:      map[findingID]findingResult{findingClientMissing: findingFail, findingClientUnsupported: findingSkipped},
			wantClass: exit.ProblemsFound,
		},
		{
			name:      "no_configuration",
			files:     map[string]string{".git/HEAD": "ref: refs/heads/main\n"},
			want:      with(dependents(findingSkipped, append(needConfiguration, findingConfigValid)...), findingConfigFound, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.config_found\n      observed:     no configuration file was found in ",
				"      remediation:  run the command in the project root, or name the file with --config or STARSHIFT_CONFIG\n",
				"  skipped  local.config_valid\n      observed:     the check was not made: it depends on local.config_found, which did not pass\n",
				"  pass     ssh.client_missing\n",
			},
		},
		{
			name:       "two_configuration_files",
			files:      map[string]string{"starshift.yaml": oneServerConfiguration, "starshift.yml": oneServerConfiguration},
			want:       with(dependents(findingSkipped, append(needConfiguration, findingConfigValid)...), findingConfigFound, findingFail),
			wantClass:  exit.ProblemsFound,
			wantStdout: []string{"the configuration file is ambiguous: "},
		},
		{
			// Case OPR-023-4: the failure names file, line and column, the
			// checks that depend on the configuration are skipped and name
			// the check, and the check of the client still runs.
			name:      "configuration_with_a_syntax_error",
			files:     withConfiguration("version: 1\nproject: [myapp\nservers: {}\n"),
			want:      with(dependents(findingSkipped, needConfiguration...), findingConfigValid, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.config_valid\n      observed:     the static validation found 1 error, 0 warnings\n                    starshift.yaml:3:",
				"  skipped  local.hook_files\n      observed:     the check was not made: it depends on local.config_valid, which did not pass\n",
				"  pass     ssh.client_missing\n",
				"  pass     ssh.client_unsupported\n",
			},
		},
		{
			name:      "configuration_that_is_not_valid",
			files:     map[string]string{"starshift.yaml": brokenConfiguration},
			want:      with(dependents(findingSkipped, needConfiguration...), findingConfigValid, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"starshift.yaml:8:5: error: services.web.helth: ",
				"      remediation:  correct what the diagnostics name, then check the file again with starshift config validate\n",
			},
		},
		{
			name:      "configuration_that_cannot_be_read",
			files:     withConfiguration(oneServerConfiguration),
			prepare:   func(t *testing.T, s *site) { t.Helper(); unreadable(t, filepath.Join(s.project, "starshift.yaml")) },
			want:      with(dependents(findingSkipped, needConfiguration...), findingConfigValid, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  pass     local.config_found\n      observed:     the configuration file was found\n",
				"the configuration file starshift.yaml cannot be read: ",
			},
		},
		{
			name:      "reference_to_a_server_that_is_not_declared",
			files:     replaced("    port: 8080\n", "    port: 8080\n    servers: [web9]\n"),
			want:      with(with(dependents(findingSkipped, without(needConfiguration, findingConfigReferences)...), findingConfigValid, findingFail), findingConfigReferences, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.config_references\n      observed:     the static validation found 1 error\n                    starshift.yaml:11:15: error: services.web.servers[0]: the service web names the entry web9, ",
				"      remediation:  correct the references that the diagnostics name, then run the checks again\n",
			},
		},
		{
			name:      "version_of_starshift_that_is_too_old",
			files:     replaced("version: 1\n", "version: 1\nminimum_tool_version: 9.0.0\n"),
			want:      with(with(dependents(findingSkipped, without(needConfiguration, findingToolVersion)...), findingConfigValid, findingFail), findingToolVersion, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.tool_version\n      observed:     the static validation found 1 error\n                    starshift.yaml:2:23: error: minimum_tool_version: ",
			},
		},
		{
			name: "two_routes_with_the_same_host_name",
			files: replaced("    port: 8080\n",
				"    port: 8080\n    routes: [{hosts: [example.com]}]\n  api:\n    port: 3000\n    routes: [{hosts: [example.com]}]\n"),
			want:      with(with(dependents(findingSkipped, without(needConfiguration, findingRouteConflicts)...), findingConfigValid, findingFail), findingRouteConflicts, findingFail),
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.route_conflicts\n      observed:     the static validation found 1 error\n                    starshift.yaml:14:23: error: services.api.routes[0].hosts[0]: a route of the service web and a route of the service api have this host name and no path prefix",
			},
		},
		{
			// Case OPR-024-4: the finding names the path and states that
			// the entry fails when it is run.
			name:  "hook_file_that_does_not_exist",
			files: withConfiguration(oneServerConfiguration + "hooks:\n  pre-deploy:\n    - .starshift/hooks/notify.sh\n    - make notify\n"),
			want:  map[findingID]findingResult{findingHookFiles: findingWarn},
			wantStdout: []string{
				"  warn     local.hook_files\n      observed:     pre-deploy[1] at pre-deploy: the file .starshift/hooks/notify.sh does not exist; the entry fails when it is run\n",
				"      remediation:  create each file and make it executable, or correct run of the entry\n",
			},
		},
		{
			name: "hook_file_that_is_not_executable",
			files: map[string]string{
				"starshift.yaml":         oneServerConfiguration + "hooks:\n  post-deploy:\n    - name: notify\n      run: scripts/notify.sh\n",
				".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1"),
				".git/HEAD":              "ref: refs/heads/main\n",
				"scripts/notify.sh":      "#!/bin/sh\n",
			},
			want:       map[findingID]findingResult{findingHookFiles: findingWarn},
			wantStdout: []string{"notify at post-deploy: the file scripts/notify.sh is not executable; the entry fails when it is run\n"},
		},
		{
			name: "sources_of_secrets_that_supply_no_value",
			files: withConfiguration(strings.Replace(oneServerConfiguration, "services:\n",
				"secrets:\n  api_token:\n    environment: API_TOKEN\n  signing_key:\n    file: keys/signing.pem\n  fetched:\n    command: touch marker-secret\nservices:\n", 1)),
			want: map[findingID]findingResult{findingSecretSources: findingWarn},
			wantStdout: []string{
				"  warn     local.secret_sources\n      observed:     api_token: the environment variable API_TOKEN is not set\n" +
					"                    signing_key: the file keys/signing.pem does not exist; not run: 1 command source\n",
			},
		},
		{
			// Case OPR-024-10: the shell is a prerequisite of a hook entry
			// that runs on the operator machine.
			name:      "shell_that_is_missing_for_a_hook_entry",
			files:     withConfiguration(oneServerConfiguration + "hooks:\n  post-deploy:\n    - echo done\n"),
			prepare:   func(_ *testing.T, s *site) { s.withoutShell() },
			want:      map[findingID]findingResult{findingShell: findingFail},
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.shell\n      observed:     the file <client>/shell/sh does not exist; the configuration declares 1 hook entry that runs on the operator machine, which this shell runs\n",
				"      remediation:  install a POSIX shell as <client>/shell/sh and make it executable, then run the checks again\n",
			},
		},
		{
			// The shell is a prerequisite of a secret command as well, and
			// a file that cannot be executed is no shell.
			name:  "shell_that_is_not_executable_for_a_secret_command",
			files: withConfiguration(strings.Replace(oneServerConfiguration, "services:\n", "secrets:\n  fetched:\n    command: touch marker-secret\nservices:\n", 1)),
			prepare: func(t *testing.T, s *site) {
				t.Helper()
				s.withoutShell()
				if err := os.WriteFile(s.shell(), []byte("#!/bin/false\n"), 0o600); err != nil {
					t.Fatalf("write a file in place of the shell: got error %v, want none", err)
				}
			},
			want:       map[findingID]findingResult{findingShell: findingFail},
			wantClass:  exit.ProblemsFound,
			wantStdout: []string{"the file <client>/shell/sh is not executable; the configuration declares 1 secret command, which this shell runs\n"},
			notStdout:  []string{"marker-secret"},
		},
		{
			// Case OPR-024-11: the severity is info, and the exit class 0.
			name:    "shell_that_is_missing_and_not_needed",
			prepare: func(_ *testing.T, s *site) { s.withoutShell() },
			wantStdout: []string{
				"  pass     local.shell\n      observed:     the file <client>/shell/sh does not exist; the configuration declares no hook entry that runs on the operator machine and no secret command, so the shell is not needed\n",
			},
		},
		{
			// Case OPR-024-12: an entry that runs in a container of the
			// release needs no shell of the operator machine.
			name: "shell_for_hook_entries_and_a_secret_command",
			files: withConfiguration(strings.Replace(oneServerConfiguration, "services:\n", "secrets:\n  fetched:\n    command: touch marker-secret\nservices:\n", 1) +
				"hooks:\n  pre-build: [echo one]\n  post-deploy: [echo two]\n  pre-switch:\n    - run: bin/migrate\n      in: release\n"),
			wantStdout: []string{"  pass     local.shell\n      observed:     the program <client>/shell/sh; the configuration declares 2 hook entries that run on the operator machine and 1 secret command, which this shell runs\n"},
		},
		{
			name:  "no_host_key_recorded",
			files: map[string]string{"starshift.yaml": inventoryConfiguration, ".git/HEAD": "ref: refs/heads/main\n", ".starshift/known_hosts": knownHostsLine("[192.0.2.12]:2222", hostKey(t, 2), "web2")},
			want:  map[findingID]findingResult{findingKnownServers: findingWarn},
			wantStdout: []string{
				"  warn     local.known_servers\n      observed:     no host key is recorded for: web1 (192.0.2.11), db1 (db1.example.com), tools (192.0.2.14)\n",
				"record the keys with starshift server trust --servers web1,db1,tools\n",
			},
		},
		{
			// Case OPR-024-13: the keys of the hops of a route are looked up under their
			// route identifiers. The key of the server under its address is
			// no key of the hop.
			name:  "no_host_key_recorded_for_a_hop",
			files: map[string]string{"starshift.yaml": behind("[ops@bastion.example.com, \"ops@10.0.0.5:2200\"]"), ".git/HEAD": "ref: refs/heads/main\n", ".starshift/known_hosts": knownHostsLine(addressBastion, hostKey(t, 3), "") + knownHostsLine(addressWeb1, hostKey(t, 1), "")},
			want:  map[findingID]findingResult{findingKnownServers: findingWarn},
			wantStdout: []string{
				"no host key is recorded for: web1 (" + routeRelay + ", " + routeLong + ")\n",
				"record the keys with starshift server trust --servers web1\n",
			},
		},
		{
			name:       "host_keys_recorded_for_every_hop",
			files:      map[string]string{"starshift.yaml": behind("ops@bastion.example.com"), ".git/HEAD": "ref: refs/heads/main\n", ".starshift/known_hosts": knownHostsLine(addressBastion, hostKey(t, 3), "") + knownHostsLine(routeWeb1, hostKey(t, 1), "")},
			wantStdout: []string{"a host key is recorded for every server that was checked: 1 server\n"},
		},
		{
			// Case OPR-024-7: the key that the account has recorded does
			// not count, and the exit class is 0.
			name:  "host_key_recorded_for_the_account_only",
			files: map[string]string{"starshift.yaml": oneServerConfiguration, ".git/HEAD": "ref: refs/heads/main\n"},
			prepare: func(t *testing.T, s *site) {
				t.Helper()
				s.write(s.home, ".ssh/known_hosts", knownHostsLine(addressWeb1, hostKey(t, 1), "web1"))
			},
			want: map[findingID]findingResult{findingKnownServers: findingWarn},
			wantStdout: []string{
				"  warn     local.known_servers\n      observed:     no host key is recorded for: web1 (192.0.2.11)\n",
				"record the keys with starshift server trust --servers web1\n",
			},
		},
		{
			// Case OPR-024-2.
			name:        "docker_that_is_missing_for_a_build",
			prepare:     func(_ *testing.T, s *site) { s.withoutProgram(programDocker) },
			want:        map[findingID]findingResult{findingDockerClient: findingFail, findingBuilder: findingSkipped},
			wantClass:   exit.ProblemsFound,
			wantQueries: noQuery(),
			wantStdout: []string{
				"  fail     local.docker_client\n      observed:     the program docker was not found in an absolute entry of PATH; the configuration builds the image of the service web\n",
				"      remediation:  install Docker with Buildx, or add its folder to PATH\n",
			},
		},
		{
			// Case OPR-024-1: the severity is info, and the exit class 0.
			// Without a build, Git is not needed either, and the check of
			// the builder is not made.
			name:  "docker_and_git_that_are_missing_for_an_image_built_elsewhere",
			files: map[string]string{"starshift.yaml": buildsElsewhere, ".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1")},
			prepare: func(_ *testing.T, s *site) {
				s.withoutProgram(programDocker)
				s.withoutProgram(programGit)
			},
			want:        map[findingID]findingResult{findingBuilder: findingSkipped},
			wantQueries: noQuery(),
			wantStdout: []string{
				"  pass     local.docker_client\n      observed:     the program docker was not found in an absolute entry of PATH; " +
					"the configuration builds no image and delivers none through the local registry, so it is not needed\n",
				"the configuration builds no image, so Git is not needed\n",
			},
		},
		{
			name:        "docker_that_is_missing_for_the_local_registry",
			files:       withConfiguration(strings.Replace(oneServerConfiguration, "image: registry.example.com/myapp/web\n", "image: myapp/web\n", 1)),
			prepare:     func(_ *testing.T, s *site) { s.withoutProgram(programDocker) },
			want:        map[findingID]findingResult{findingDockerClient: findingFail, findingBuilder: findingSkipped},
			wantClass:   exit.ProblemsFound,
			wantQueries: noQuery(),
		},
		{
			// Case OPR-024-5: Git is needed for a build from the commit,
			// also where the version is given.
			name:      "git_that_is_missing_for_a_build_from_the_commit",
			prepare:   func(_ *testing.T, s *site) { s.withoutProgram(programGit) },
			env:       map[string]string{"STARSHIFT_VERSION": "1.2.3"},
			want:      map[findingID]findingResult{findingGit: findingFail},
			wantClass: exit.ProblemsFound,
			wantStdout: []string{
				"  fail     local.git\n      observed:     the program git was not found in an absolute entry of PATH; the project lies in the Git working tree ",
				"; the build takes its source from the commit that is checked out (build.source: commit)\n",
				"      remediation:  install Git, or add its folder to PATH\n",
			},
		},
		{
			name:        "builder_without_docker",
			files:       replaced("servers:\n", "build:\n  builder: remote-amd64\nservers:\n"),
			prepare:     func(_ *testing.T, s *site) { s.withoutProgram(programDocker) },
			want:        map[findingID]findingResult{findingDockerClient: findingFail, findingBuilder: findingSkipped},
			wantClass:   exit.ProblemsFound,
			wantQueries: noQuery(),
		},
		{
			name:  "project_outside_a_git_working_tree",
			files: map[string]string{"starshift.yaml": oneServerConfiguration, ".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1")},
			want:  map[findingID]findingResult{findingGit: findingFail},
			wantStdout: []string{
				"      remediation:  place the project in a Git repository, or set build.source to working_tree and supply a version\n",
			},
			wantClass: exit.ProblemsFound,
		},
		{
			// Case DST-017-3, for doctor: a build from the working tree
			// outside a Git working tree needs no Git.
			name: "build_from_the_working_tree_without_git",
			files: map[string]string{
				"starshift.yaml":         strings.Replace(oneServerConfiguration, "servers:\n", "build:\n  source: working_tree\nservers:\n", 1),
				".starshift/known_hosts": knownHostsLine(addressWeb1, hostKey(t, 1), "web1"),
			},
			prepare:    func(_ *testing.T, s *site) { s.withoutProgram(programGit) },
			wantStdout: []string{"; the build takes the working tree as it is, so Git is not needed, and a version must be supplied\n"},
		},
		{
			name:    "folder_of_the_log_files_with_open_modes",
			prepare: func(t *testing.T, s *site) { t.Helper(); folder(t, filepath.Join(s.home, "state", "starshift"), 0o755) },
			want:    map[findingID]findingResult{findingLogDirectory: findingWarn},
			wantStdout: []string{
				"/state/starshift has the mode 0755, which grants access to the group or to others; it must have the mode 0700\n",
			},
		},
		{
			name:       "local_log_files_that_are_turned_off",
			env:        map[string]string{"STARSHIFT_LOG_FILES": "off"},
			wantStdout: []string{"  pass     local.log_directory\n      observed:     the local log files are turned off with STARSHIFT_LOG_FILES\n"},
		},
		{
			// The severity is info: the finding passes and names the
			// variables, never their values.
			name: "variables_that_are_not_recognised",
			env:  map[string]string{"STARSHIFT_SERVRS": "value-of-a-variable", "STARSHIFT_DEBUG": "1", "STARSHIFT_EMPTY": "", "STARSHIFT_SSH_PROFILE": "isolated"},
			wantStdout: []string{
				"  pass     local.environment_variables\n      observed:     set and not recognised, so without effect: STARSHIFT_DEBUG, STARSHIFT_SERVRS\n",
			},
			notStdout: []string{"value-of-a-variable", "STARSHIFT_EMPTY", "STARSHIFT_SSH_PROFILE"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// without returns identifiers without one of them.
func without(ids []findingID, left ...findingID) []findingID {
	var kept []findingID
	for _, id := range ids {
		if !slices.Contains(left, id) {
			kept = append(kept, id)
		}
	}
	return kept
}

// folder creates a directory with exactly the mode.
func folder(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("create %s: got error %v, want none", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("set the mode of %s: got error %v, want none", path, err)
	}
}

// unreadable takes every permission from a file, until the test ends. A
// test of a file that cannot be read is skipped for the superuser, who
// reads every file.
func unreadable(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the superuser can read every file")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatalf("set the mode of %s: got error %v, want none", path, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o600); err != nil {
			t.Errorf("set the mode of %s back: got error %v, want none", path, err)
		}
	})
}

// Several findings in one run: every blocking finding is counted in the
// one error, warnings do not change the exit class, and the document
// holds the same findings.
//
// Spec: OPR-023
// Spec: CLI-023
// Spec: CLI-030
func TestDoctor_SeveralFindings(t *testing.T) {
	golden := goldenFolder(t, "doctor")
	tt := doctorCase{
		name: "several_findings",
		files: map[string]string{
			"starshift.yaml": strings.Replace(oneServerConfiguration, "services:\n", "secrets:\n  api_token:\n    environment: API_TOKEN\nservices:\n", 1) +
				"hooks:\n  pre-deploy:\n    - .starshift/hooks/notify.sh\n",
		},
		prepare: func(t *testing.T, s *site) {
			t.Helper()
			s.withoutClient()
			s.withoutProgram(programGit)
			folder(t, filepath.Join(s.home, "state", "starshift", "logs"), 0o750)
		},
		env: map[string]string{"STARSHIFT_SERVRS": "value-of-a-variable"},
		want: map[findingID]findingResult{
			findingHookFiles: findingWarn, findingSecretSources: findingWarn, findingClientMissing: findingFail, findingClientUnsupported: findingSkipped,
			findingKnownServers: findingWarn, findingGit: findingFail, findingLogDirectory: findingWarn,
		},
		wantClass:  exit.ProblemsFound,
		jsonGolden: true,
		wantStdout: []string{"Results: 9 pass, 4 warn, 2 fail, 1 skipped, 0 unknown.\n"},
		notStdout:  []string{"value-of-a-variable"},
	}
	tt.run(t, golden)
}

// Without --remote and --reachability, doctor resolves no secret, runs
// no hook and no command of the configuration, and contacts no server:
// each declared command of the test would create a marker file. The
// command config validate reports nothing for a hook file that is
// missing.
//
// Cases OPR-023-7, without --remote, OPR-024-3 and OPR-024-4.
//
// Spec: OPR-023
// Spec: OPR-024
func TestDoctor_RunsNoCommandOfTheConfiguration(t *testing.T) {
	s := newDoctorSite(t, inOrder(t, declaredCommands))
	for _, form := range []string{outputText, outputJSON} {
		got := s.run(invocation{args: []string{"doctor", "--output", form}})
		if got.class != exit.Success {
			t.Fatalf("doctor with %s output: got the exit class %d, standard output %q and standard error %q, want 0", form, got.class, got.stdout, got.stderr)
		}
		if form == outputText && !strings.Contains(got.stdout, "declared: 2 secrets; every file source and every environment source can supply a value; not run: 2 command sources\n") {
			t.Errorf("standard output: got %q, want the finding that no command source was run", got.stdout)
		}
	}
	markers, err := filepath.Glob(filepath.Join(s.project, "marker-*"))
	if err != nil {
		t.Fatalf("list the marker files: got error %v, want none", err)
	}
	if len(markers) > 0 {
		t.Errorf("marker files: got %q, want none: no hook and no command of a secret runs", markers)
	}
	s.contactedNothing()

	// The static validation reports nothing for the file of a hook.
	withHook := newDoctorSite(t, inOrder(t, oneServerConfiguration+"hooks:\n  pre-deploy:\n    - .starshift/hooks/notify.sh\n"))
	if got := withHook.run(invocation{args: []string{"config", "validate"}}); got.class != exit.Success || got.stderr != "" {
		t.Errorf("config validate: got the exit class %d and standard error %q, want 0 and nothing reported for the hook file", got.class, got.stderr)
	}
}

// A finding that quotes the configuration follows the redaction of the
// diagnostics: a value that the configuration read from an environment
// variable is replaced, and no finding holds the value of a secret
// source.
//
// Spec: OPR-024
// Spec: CFG-045
func TestDoctor_FindingsHoldNoValueOfAVariable(t *testing.T) {
	configuration := strings.Replace(oneServerConfiguration, "services:\n",
		"secrets:\n  signing_key:\n    file: ${KEY_FOLDER}/signing.pem\n  api_token:\n    environment: API_TOKEN\nservices:\n", 1)
	s := newDoctorSite(t, inOrder(t, configuration))
	env := map[string]string{"KEY_FOLDER": "keys-of-the-operator", "API_TOKEN": "value-of-the-token"}
	for _, form := range []string{outputText, outputJSON} {
		got := s.run(invocation{args: []string{"doctor", "--output", form}, env: env})
		if got.class != exit.Success {
			t.Fatalf("doctor with %s output: got the exit class %d and standard error %q, want 0", form, got.class, got.stderr)
		}
		if !strings.Contains(got.stdout, "signing_key: the file [redacted]/signing.pem does not exist") {
			t.Errorf("standard output with %s output: got %q, want the finding with the value of the variable replaced", form, got.stdout)
		}
		for _, value := range []string{"keys-of-the-operator", "value-of-the-token"} {
			if strings.Contains(got.stdout+got.stderr, value) {
				t.Errorf("output with %s output: got %q and %q, want no %q", form, got.stdout, got.stderr, value)
			}
		}
	}
}

// The options of the checks that need a server are no options of this
// version, and --servers applies with them only: each is a usage error,
// before anything is checked.
//
// Case OPR-023-3.
//
// Spec: OPR-023
// Spec: CLI-006
func TestDoctor_Usage(t *testing.T) {
	twoEnvironments := validConfiguration + "  production: {}\n"
	tests := []struct {
		name          string
		configuration string
		args          []string
		wantCode      exit.Code
		want          string
	}{
		{name: "servers_without_remote", args: []string{"doctor", "--servers", "web-1"}, wantCode: exit.UsageOptionNotApplicable, want: "--servers does not apply to doctor"},
		{name: "remote", args: []string{"doctor", "--remote"}, wantCode: exit.UsageUnknownOption, want: "--remote is not an option of doctor"},
		{name: "reachability", args: []string{"doctor", "--reachability"}, wantCode: exit.UsageUnknownOption, want: "--reachability is not an option of doctor"},
		{name: "snapshot", args: []string{"doctor", "--snapshot", "diag.tar.gz"}, wantCode: exit.UsageUnknownOption, want: "--snapshot is not an option of doctor"},
		{name: "argument", args: []string{"doctor", "web-1"}, wantCode: exit.UsageUnexpectedArgument, want: "doctor takes no argument"},
		{name: "timeout", args: []string{"doctor", "--timeout", "10s"}, wantCode: exit.UsageOptionNotApplicable, want: "--timeout does not apply to doctor"},
		{name: "environment_that_is_not_declared", args: []string{"doctor", "--environment", "qa"}, wantCode: exit.UsageUnknownEnvironment, want: "qa"},
		{
			name: "no_environment_selected", configuration: twoEnvironments, args: []string{"doctor"},
			wantCode: exit.UsageEnvironmentRequired, want: "--environment",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configuration := tt.configuration
			if configuration == "" {
				configuration = validConfiguration
			}
			s := newDoctorSite(t, map[string]string{"starshift.yaml": configuration})
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.wantCode) {
				t.Errorf("got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), exit.Usage, tt.wantCode)
			}
			if got.stdout != "" || !strings.Contains(got.stderr, tt.want) || !strings.Contains(got.stderr, "Usage: starshift doctor ") {
				t.Errorf("got standard output %q and standard error %q, want no result, %q and the synopsis", got.stdout, got.stderr, tt.want)
			}
			// Nothing was looked for: the client was not started.
			if _, err := os.Lstat(filepath.Join(s.client, standInStartsFile)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("starts of the client: got the file of its starts (error %v), want no start before the command line is valid", err)
			}
		})
	}
}

// The command has nothing to bring to an orderly end: a signal ends it
// at once with the exit class of the signal, and the client that was
// printing its version is ended.
//
// Spec: CLI-032
func TestDoctor_Signal(t *testing.T) {
	tests := []struct {
		name      string
		signal    os.Signal
		wantClass exit.Class
	}{
		{name: "interrupt", signal: os.Interrupt, wantClass: exit.Interrupted},
		{name: "termination", signal: syscall.SIGTERM, wantClass: exit.Terminated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newDoctorSite(t, inOrder(t, oneServerConfiguration))
			s.behave(standInBehaviour{VersionHangs: true})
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

// The command contacts no server, also for an inventory with several
// servers: every start of the client has the one argument that prints
// its version, none names a server, and the client receives nothing of
// the environment but what a client always receives. No runtime
// directory is created, because no connection is prepared.
//
// Spec: OPR-023
// Spec: HST-013
func TestDoctor_ContactsNoServer(t *testing.T) {
	files := inOrder(t, inventoryConfiguration)
	s := newDoctorSite(t, files)
	// The servers would answer: the stand-in knows each of them.
	s.behave(standInBehaviour{Version: clientVersion, Hosts: map[string]standInHost{
		addressWeb1: {Keys: offered(hostKey(t, 1)), Script: freeLocks()},
		addressWeb2: {Port: 2222, Keys: offered(hostKey(t, 2)), Script: freeLocks()},
	}})
	env := map[string]string{"SSH_AUTH_SOCK": filepath.Join(s.home, "agent.socket"), "STARSHIFT_KNOWN_HOSTS": knownHostsLine(addressWeb2, hostKey(t, 2), "")}
	for _, form := range []string{outputText, outputJSON} {
		got := s.run(invocation{args: []string{"doctor", "--output", form}, env: env})
		if got.class != exit.Success {
			t.Fatalf("doctor with %s output: got the exit class %d and standard error %q, want 0", form, got.class, got.stderr)
		}
	}
	data, err := os.ReadFile(filepath.Join(s.client, standInStartsFile))
	if err != nil {
		t.Fatalf("read the starts of the stand-in: got error %v, want the file", err)
	}
	starts := 0
	for line := range strings.Lines(string(data)) {
		var start standInStart
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			t.Fatalf("decode a start of the stand-in: got error %v, want none", err)
		}
		starts++
		if !slices.Equal(start.Args, []string{"-V"}) {
			t.Errorf("start of the client: got the arguments %q, want -V alone: no server is named", start.Args)
		}
		for _, entry := range start.Env {
			name, _, _ := strings.Cut(entry, "=")
			if !slices.Contains([]string{"PATH", "HOME", "USER", "LOGNAME"}, name) {
				t.Errorf("environment of the client: got the variable %s, want neither the agent nor a variable of starshift", name)
			}
		}
	}
	if starts != 2 {
		t.Errorf("starts of the client: got %d, want one for each of the 2 runs", starts)
	}
	s.contactedNothing()
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("runtime directories: got %q, want none created", left)
	}
}

// The command changes nothing on the operator machine: a runtime
// directory that an earlier invocation left when it was killed stays in
// place, and the command reports nothing about it. The next command that
// contacts servers removes it.
//
// Spec: OPR-023
// Spec: SEC-026
func TestDoctor_LeavesTheRuntimeDirectoryOfAnEarlierInvocation(t *testing.T) {
	s := newDoctorSite(t, inOrder(t, oneServerConfiguration))
	stale := filepath.Join(s.runtime, "starshift", "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatalf("create the directory of the killed invocation: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(stale, "ssh_config"), []byte("# left behind\n"), 0o600); err != nil {
		t.Fatalf("write a file of the killed invocation: got error %v, want none", err)
	}
	// The test removes what it left, as the next command that contacts
	// servers would.
	defer func() {
		if err := os.RemoveAll(filepath.Join(s.runtime, "starshift")); err != nil {
			t.Errorf("remove the directory of the killed invocation: got error %v, want none", err)
		}
	}()
	before := s.tree()
	got := s.run(invocation{args: []string{"doctor"}})
	if got.class != exit.Success || got.stderr != "" {
		t.Errorf("doctor: got the exit class %d and standard error %q, want 0 and no word about the directory", got.class, got.stderr)
	}
	if strings.Contains(got.stdout, s.runtime) {
		t.Errorf("standard output: got %q, want no finding about the runtime directory", got.stdout)
	}
	if after := s.tree(); after != before {
		t.Errorf("files after the run:\n got %s\nwant them unchanged, %s", after, before)
	}
}

// doctorDocuments returns runs of doctor that write its document: with
// every check passed, and with blocking findings.
func doctorDocuments(t *testing.T) []written {
	t.Helper()
	var all []written
	passed := newDoctorSite(t, inOrder(t, oneServerConfiguration))
	for _, args := range [][]string{{"doctor", "--output", "json"}, {"doctor", "--output=json", "-vv"}} {
		all = append(all, written{name: "starshift_" + strings.Join(args, "_"), got: passed.run(invocation{args: args})})
	}
	all = append(all, written{name: "starshift_doctor_on_terminals", got: passed.run(invocation{args: []string{"doctor", "--output", "json"}, terminal: true})})
	failed := newDoctorSite(t, map[string]string{"starshift.yaml": brokenConfiguration})
	failed.withoutClient()
	all = append(all, written{name: "starshift_doctor_with_blocking_findings", got: failed.run(invocation{args: []string{"doctor", "--output", "json"}})})
	return all
}
