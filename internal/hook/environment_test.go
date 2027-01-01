package hook

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/subprocess"
)

// environmentProgram is the name under which the test binary acts as a
// program that writes its whole environment to standard output, each
// variable followed by a NUL byte, as the system holds it for a process
// that an entry starts. It needs no /proc, which macOS does not have.
const environmentProgram = "print-environment"

// TestMain runs the tests, or acts as the program of environmentProgram
// when the test binary was started under that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == environmentProgram {
		printEnvironment()
		return
	}
	m.Run()
}

// printEnvironment writes the environment of the process.
func printEnvironment() {
	var all bytes.Buffer
	for _, variable := range os.Environ() {
		all.WriteString(variable)
		all.WriteByte(0)
	}
	if _, err := os.Stdout.Write(all.Bytes()); err != nil {
		panic(err)
	}
}

// printing returns an entry text that writes its whole environment to the
// file environment in the project root, through the test binary under
// the name environmentProgram in the folder bin of the project.
func printing(t *testing.T, p *project) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	program := filepath.Join(p.bin, environmentProgram)
	if err := os.Symlink(binary, program); err != nil && !errors.Is(err, fs.ErrExist) {
		t.Fatalf("place the program that writes the environment: got error %v, want none", err)
	}
	return "'" + program + "' >environment\n: done"
}

// environmentOf runs an entry that writes its environment and returns
// the variables.
func environmentOf(t *testing.T, p *project, point Point, entry Entry, variables Variables) map[string]string {
	t.Helper()
	entry.Run = printing(t, p)
	result := p.runner().RunEntry(t.Context(), point, entry, variables, place())
	wantStatus(t, result, StatusSucceeded)
	got := map[string]string{}
	for _, variable := range bytes.Split(p.read("environment"), []byte{0}) {
		if len(variable) == 0 {
			continue
		}
		name, value, found := strings.Cut(string(variable), "=")
		if !found {
			t.Fatalf("entry %q of the environment: got no name and value", variable)
		}
		if _, twice := got[name]; twice {
			t.Errorf("variable %s of the entry: got it twice, want each name once", name)
		}
		got[name] = value
	}
	return got
}

// ofShell returns the names of the variables that a shell sets itself.
func ofShell() []string {
	return []string{"PWD", "OLDPWD", "SHLVL", "_"}
}

// wantEnvironment compares the environment of an entry with exactly the
// wanted variables. The variables that a shell sets itself are left out.
func wantEnvironment(t *testing.T, got, want map[string]string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if value, set := got[name]; !set || value != want[name] {
			t.Errorf("variable %s of the entry: got %q (set: %t), want %q", name, value, set, want[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if _, wanted := want[name]; !wanted && !slices.Contains(ofShell(), name) {
			t.Errorf("variable %s of the entry: got it with the value %q, want only the variables that HKS-006 permits", name, got[name])
		}
	}
}

// empty returns every variable of HKS-007 with the empty string.
func empty() map[string]string {
	want := map[string]string{}
	for _, name := range []string{
		"STARSHIFT_HOOK", "STARSHIFT_HOOK_NAME", "STARSHIFT_COMMAND", "STARSHIFT_OPERATION_ID", "STARSHIFT_PROJECT", "STARSHIFT_ENVIRONMENT",
		"STARSHIFT_CONFIG_FILE", "STARSHIFT_STARTED_AT", "STARSHIFT_VERSION", "STARSHIFT_SOURCE_DIR", "STARSHIFT_IMAGE", "STARSHIFT_IMAGES",
		"STARSHIFT_IMAGE_PLATFORMS", "STARSHIFT_IMAGE_DIGEST", "STARSHIFT_RELEASE", "STARSHIFT_PREVIOUS_RELEASE", "STARSHIFT_PREVIOUS_VERSION",
		"STARSHIFT_SERVERS", "STARSHIFT_SERVICES", "STARSHIFT_BATCH_INDEX", "STARSHIFT_BATCH_COUNT", "STARSHIFT_BATCH_SERVERS",
		"STARSHIFT_BATCH_ADDRESSES", "STARSHIFT_BATCH_OUTCOME", "STARSHIFT_BATCH_SUCCEEDED", "STARSHIFT_BATCH_FAILED", "STARSHIFT_BATCH_UNKNOWN",
		"STARSHIFT_OUTCOME", "STARSHIFT_EXIT_CODE", "STARSHIFT_FAILED_PHASE", "STARSHIFT_ERROR_MESSAGE", "STARSHIFT_DURATION_SECONDS",
		"STARSHIFT_PREVIOUS_IMAGE_DIGEST",
	} {
		want[name] = ""
	}
	return want
}

// The whole environment of an entry, compared with exactly what the four
// rows of HKS-006 permit: the variables of the first row that are set,
// those that pass_environment selects, the secrets of the entry and the
// variables of HKS-007. HKS-006-1, HKS-006-4, HKS-007-1, HKS-008-1 and
// HKS-008-2 at the level of the package.
//
// Spec: HKS-006, HKS-007, HKS-008, HKS-021
func TestRunEntry_Environment(t *testing.T) {
	// A variable of the process that runs the tests, which no row names.
	t.Setenv("STARSHIFT_TEST_PROBE_OF_THE_PROCESS", "probe-of-the-process")
	t.Setenv("HOOK_TEST_PROBE_OF_THE_PROCESS", "probe-of-the-process")

	p := newProject(t)
	fixed := map[string]string{
		"PATH": p.bin + ":/usr/bin:/bin", "HOME": p.home, "USER": "tester", "LOGNAME": "tester", "SHELL": "/bin/sh",
		"LANG": "C", "LC_ALL": "C", "LC_CTYPE": "C", "TZ": "UTC", "TMPDIR": p.home,
		"XDG_CONFIG_HOME": p.home + "/config", "XDG_DATA_HOME": p.home + "/data", "XDG_STATE_HOME": p.home + "/state",
		"XDG_CACHE_HOME": p.home + "/cache", "XDG_RUNTIME_DIR": p.home + "/run", "CI": "true",
	}
	if len(fixed) != len(subprocess.Inherited()) {
		t.Fatalf("variables of the first row in the test: got %d, want %d", len(fixed), len(subprocess.Inherited()))
	}
	for name, value := range fixed {
		p.set(name, value)
	}
	// Variables of the starshift process that no row names.
	p.set("GITHUB_TOKEN", "token-that-stays")
	p.set("SSH_AUTH_SOCK", "/run/agent-of-the-operator")
	p.set("AWSOME", "not-selected")
	// Variables that pass_environment selects.
	p.set("DOCKER_CONFIG", "/home/tester/.docker")
	p.set("AWS_REGION", "eu-test-1")
	p.set("AWS_PROFILE", "")
	// Variables of the starshift process with the reserved prefix.
	p.set("STARSHIFT_OUTCOME", "of-the-process")
	p.set("STARSHIFT_CONFIG", "of-the-process")
	p.set("STARSHIFT_HOOK", "of-an-outer-invocation")
	// Sources of defined secrets.
	p.set("DB_PASSWORD", "password-of-the-database-71c0")
	p.set("API_TOKEN", "token-of-the-interface-5e2b")
	p.set("DB_HOST", "db.test")
	p.definitions = []secret.Definition{
		{Name: "db_password", Kind: secret.SourceEnvironment, Source: "DB_PASSWORD"},
		{Name: "api_token", Kind: secret.SourceEnvironment, Source: "API_TOKEN"},
		{Name: "chat_webhook", Kind: secret.SourceFile, Source: "webhook"},
		{Name: "zone", Kind: secret.SourceEnvironment, Source: "TZ"},
	}
	p.resolved("db_password", []byte("password-of-the-database-71c0"))
	p.resolved("api_token", []byte("token-of-the-interface-5e2b"))
	p.resolved("chat_webhook", []byte("https://chat.test/hook/4f2a91c"))
	p.resolved("zone", []byte("UTC"))
	p.clock = func() time.Time { return started().Add(95*time.Second + 400*time.Millisecond) }

	entry := local("notify", "")
	entry.Secrets = []string{"chat_webhook", "db_password"}
	entry.PassEnvironment = []string{"DOCKER_CONFIG", "AWS_*", "DB_*", "NOT_SET_ANYWHERE", "STARSHIFT_CONFIG", "STAR*", "*", "API_TOKEN", "TZ"}
	variables := known(p)
	variables.Version = "4f2a91c"
	variables.Release = "20261229-143015-3f9a1c2b"
	variables.Servers = []string{"web1", "web2"}
	variables.Services = []string{"web", "worker"}
	variables.Image = "registry.test/shop@sha256:1111"
	variables.Images = []string{"registry.test/shop@sha256:1111", "registry.test/worker@sha256:2222"}
	variables.ImagePlatforms = []string{"linux/amd64", "linux/arm64"}
	variables.ImageDigest = "sha256:1111"
	variables.Outcome = "succeeded"

	got := environmentOf(t, p, PostDeploy, entry, variables)

	want := empty()
	// Row 1, without the source of a secret.
	maps.Copy(want, fixed)
	delete(want, "TZ")
	// Row 2, without the sources of secrets and the reserved names.
	maps.Copy(want, map[string]string{"DOCKER_CONFIG": "/home/tester/.docker", "AWS_REGION": "eu-test-1", "AWS_PROFILE": "", "DB_HOST": "db.test"})
	// Row 3.
	maps.Copy(want, map[string]string{"chat_webhook": "https://chat.test/hook/4f2a91c", "db_password": "password-of-the-database-71c0"})
	// Row 4.
	maps.Copy(want, map[string]string{
		"STARSHIFT_HOOK":             "post-deploy",
		"STARSHIFT_HOOK_NAME":        "notify",
		"STARSHIFT_COMMAND":          "deploy",
		"STARSHIFT_OPERATION_ID":     operation,
		"STARSHIFT_PROJECT":          "shop",
		"STARSHIFT_ENVIRONMENT":      "production",
		"STARSHIFT_CONFIG_FILE":      p.root + "/starshift.yaml",
		"STARSHIFT_STARTED_AT":       "2026-12-29T14:30:15Z",
		"STARSHIFT_VERSION":          "4f2a91c",
		"STARSHIFT_IMAGE":            "registry.test/shop@sha256:1111",
		"STARSHIFT_IMAGES":           "registry.test/shop@sha256:1111 registry.test/worker@sha256:2222",
		"STARSHIFT_IMAGE_PLATFORMS":  "linux/amd64,linux/arm64",
		"STARSHIFT_IMAGE_DIGEST":     "sha256:1111",
		"STARSHIFT_RELEASE":          "20261229-143015-3f9a1c2b",
		"STARSHIFT_SERVERS":          "web1,web2",
		"STARSHIFT_SERVICES":         "web,worker",
		"STARSHIFT_OUTCOME":          "succeeded",
		"STARSHIFT_DURATION_SECONDS": "95",
	})
	wantEnvironment(t, got, want)

	// HKS-008-1 and HKS-008-2: neither the name nor the value of a
	// secret that the entry does not name, and no source variable.
	for name, value := range got {
		if name == "api_token" || name == "API_TOKEN" || name == "DB_PASSWORD" || strings.Contains(value, "token-of-the-interface-5e2b") {
			t.Errorf("variable %s of the entry: got the name or the value of a secret that the entry does not name", name)
		}
	}
	// HKS-021: the two marks of a nested invocation.
	if got["STARSHIFT_HOOK"] == "" || got["STARSHIFT_OPERATION_ID"] == "" {
		t.Errorf("marks of a nested invocation: got STARSHIFT_HOOK %q and STARSHIFT_OPERATION_ID %q, want both with a value",
			got["STARSHIFT_HOOK"], got["STARSHIFT_OPERATION_ID"])
	}
}

// An entry without secrets and without pass_environment, in an
// invocation that sets only a search path: it receives that variable and
// those of HKS-007, each of which is set, also where it has no value.
// HKS-007-4 at the level of the package.
//
// Spec: HKS-006, HKS-007
func TestRunEntry_Environment_Least(t *testing.T) {
	p := newProject(t)
	p.variables = map[string]string{"PATH": "/usr/bin:/bin", "GITHUB_TOKEN": "token-that-stays"}
	got := environmentOf(t, p, PreBuild, Entry{ID: "pre-build[1]", In: InLocal, Timeout: long}, Variables{})
	want := empty()
	maps.Copy(want, map[string]string{
		"PATH": "/usr/bin:/bin", "STARSHIFT_HOOK": "pre-build", "STARSHIFT_HOOK_NAME": "pre-build[1]",
		"STARSHIFT_STARTED_AT": "0001-01-01T00:00:00Z",
	})
	wantEnvironment(t, got, want)

	// An entry that is written with "set -u" reads a variable that has
	// no value at its hook point.
	strict := local("strict", `set -u; echo "release: [$STARSHIFT_RELEASE] batch: [$STARSHIFT_BATCH_INDEX] error: [$STARSHIFT_ERROR_MESSAGE]"`)
	q := newProject(t)
	wantStatus(t, runOne(t, q, strict), StatusSucceeded)
	if got, want := q.lines(), []string{"release: [] batch: [] error: []"}; !slices.Equal(got, want) {
		t.Errorf("output: got %q, want %q", got, want)
	}
}

// Where two rows supply the same name, the later row wins: a secret
// over a variable of the starshift process, and a variable of HKS-007
// over a secret.
//
// Spec: HKS-006
func TestRunEntry_Environment_LaterRowWins(t *testing.T) {
	p := newProject(t)
	p.set("LANG", "of-the-process")
	p.set("deploy_key", "of-the-process")
	p.resolved("LANG", []byte("value-of-the-secret-LANG"))
	p.resolved("deploy_key", []byte("value-of-the-secret-deploy_key"))
	p.resolved("STARSHIFT_PROJECT", []byte("value-of-the-secret-STARSHIFT_PROJECT"))
	entry := local("pre-build[1]", "")
	entry.PassEnvironment = []string{"deploy_key"}
	entry.Secrets = []string{"LANG", "deploy_key", "STARSHIFT_PROJECT"}
	got := environmentOf(t, p, PreBuild, entry, known(p))
	for name, want := range map[string]string{
		"LANG": "value-of-the-secret-LANG", "deploy_key": "value-of-the-secret-deploy_key", "STARSHIFT_PROJECT": "shop",
	} {
		if got[name] != want {
			t.Errorf("variable %s of the entry: got %q, want %q", name, got[name], want)
		}
	}
}

// A secret reaches an entry with its value unchanged, line feeds
// included.
//
// Spec: HKS-008
func TestRunEntry_SecretValueUnchanged(t *testing.T) {
	const value = "first line of a key\n  second line \t\n\nlast line without an end: äöü ✓ $HOME `date` 'quoted' \\n"
	p := newProject(t)
	p.resolved("deploy_key", []byte(value))
	entry := local("sign", `printf '%s' "$deploy_key" >received`)
	entry.Secrets = []string{"deploy_key"}
	wantStatus(t, runOne(t, p, entry), StatusSucceeded)
	if got := string(p.read("received")); got != value {
		t.Errorf("value that the entry received: got %q, want %q", got, value)
	}
}

// An entry whose secret has no value, or a value that cannot be an
// environment variable, does not run.
//
// Spec: HKS-008
func TestRunEntry_SecretNotDelivered(t *testing.T) {
	tests := []struct {
		name string
		// content is the value of the secret, and nil for a secret that
		// is not resolved.
		content []byte
		secret  string
		cause   string
	}{
		{name: "not_resolved", secret: "deploy_key", cause: "not resolved"},
		{name: "resolved_without_a_value", secret: "deploy_key", content: []byte{}, cause: "not resolved"},
		{name: "nul_byte", secret: "deploy_key", content: []byte("value-with\x00a-nul-byte"), cause: "NUL byte"},
		{name: "no_valid_text", secret: "deploy_key", content: []byte("value-with-\xff\xfe-bytes"), cause: "no valid UTF-8"},
		{name: "larger_than_the_limit", secret: "deploy_key", content: bytes.Repeat([]byte("x"), maxVariable+1), cause: "larger than 64 KiB"},
		{name: "name_that_is_no_variable_name", secret: "deploy-key", content: []byte("value-of-the-secret"), cause: "name of an environment variable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			if tt.content != nil {
				p.resolved(tt.secret, tt.content)
			}
			entry := local("sign", "echo ran >ran")
			entry.Secrets = []string{tt.secret}
			result := runOne(t, p, entry)
			wantStatus(t, result, StatusFailed)
			if !strings.Contains(result.Cause, tt.cause) || !strings.Contains(result.Cause, tt.secret) {
				t.Errorf("cause: got %q, want one that names the secret %s and %q", result.Cause, tt.secret, tt.cause)
			}
			if p.exists("ran") {
				t.Errorf("file that the entry writes: got one, want none, because the entry does not run")
			}
			if len(tt.content) >= 10 && strings.Contains(renderings(result, result.Failure(exit.Failed)), string(tt.content[:10])) {
				t.Errorf("result and error: got a part of the value in them, want none")
			}
		})
	}
}

// A value of exactly 64 KiB is delivered.
//
// Spec: HKS-008
func TestRunEntry_SecretAtTheLimit(t *testing.T) {
	p := newProject(t)
	p.resolved("bundle", bytes.Repeat([]byte("x"), maxVariable))
	entry := local("sign", `printf '%s' "$bundle" | wc -c`)
	entry.Secrets = []string{"bundle"}
	wantStatus(t, runOne(t, p, entry), StatusSucceeded)
	if got := p.lines(); len(got) != 1 || strings.TrimSpace(got[0]) != "65536" {
		t.Errorf("length of the value that the entry received: got %q, want 65536", got)
	}
}

// The check that a command makes when it has resolved the secrets of the
// entries: one error for each secret whose value cannot be an
// environment variable, which names the entries that receive it and
// nothing of the value.
//
// Spec: HKS-008
func TestRunner_CheckSecrets(t *testing.T) {
	p := newProject(t)
	p.resolved("fine", []byte("value-that-is-fine"))
	p.resolved("binary", []byte("MARKER-in-a-binary-value\x00\x01"))
	p.resolved("broken", []byte("MARKER-in-a-broken-value\xff"))
	p.resolved("large", bytes.Repeat([]byte("MARKER-large-"), 6000))
	with := func(id string, secrets ...string) Entry {
		entry := local(id, "true")
		entry.Secrets = secrets
		return entry
	}
	release := with("migrate", "binary")
	release.In = InRelease
	entries := []Entry{
		with("pre-build[1]", "fine"),
		with("scan", "broken", "fine", "not_resolved"),
		release,
		with("notify", "large", "broken"),
		with("post-deploy[2]", "binary", "broken"),
	}
	failures := p.runner().CheckSecrets(entries)
	if len(failures) != 3 {
		t.Fatalf("errors: got %d (%v), want one for each of the secrets broken, binary and large", len(failures), failures)
	}
	checkFailure(t, failures[0], exit.SecretNotDeliverable, exit.Refused, "the secret broken", "no valid UTF-8", "the hook entries scan, notify and post-deploy[2]")
	checkFailure(t, failures[1], exit.SecretNotDeliverable, exit.Refused, "the secret binary", "NUL byte", "the hook entries migrate and post-deploy[2]")
	checkFailure(t, failures[2], exit.SecretNotDeliverable, exit.Refused, "the secret large", "larger than 64 KiB", "the hook entry notify")
	for _, failure := range failures {
		if strings.Contains(renderings(failure, *failure), "MARKER") {
			t.Errorf("error %s: got a part of the value in it, want none", failure.Message)
		}
	}
	if failures := p.runner().CheckSecrets(entries[:1]); len(failures) != 0 {
		t.Errorf("errors for an entry whose secret can be delivered: got %v, want none", failures)
	}
	if failures := New(Options{}).CheckSecrets(entries); len(failures) != 0 {
		t.Errorf("errors of a runner without secrets: got %v, want none: a secret without a value is left out", failures)
	}
}

// Without the functions of the caller an entry receives the variables of
// HKS-007 and nothing else.
//
// Spec: HKS-006
func TestRunner_Environment_WithoutFunctions(t *testing.T) {
	r := New(Options{})
	entry := local("pre-build[1]", "true")
	entry.PassEnvironment = []string{"PATH", "A*"}
	environment, cause := r.environment(PreBuild, entry, Variables{}, started())
	if cause != "" || len(environment) != len(empty()) {
		t.Fatalf("environment: got %d variables and the cause %q, want the %d variables of HKS-007", len(environment), cause, len(empty()))
	}
	for _, variable := range environment {
		if !strings.HasPrefix(variable, "STARSHIFT_") {
			t.Errorf("variable of the entry: got %q, want only the variables of HKS-007", variable)
		}
	}
}
