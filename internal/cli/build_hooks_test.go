package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// builtImage is the image ID that the build of a test returns.
const builtImage = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

// noting returns an entry that appends its hook point and the named
// variables to the file notes of the project.
func noting(names ...string) string {
	line := "$STARSHIFT_HOOK"
	for _, name := range names {
		line += "|$STARSHIFT_" + name
	}
	return `{run: "set -u; echo \"` + line + `\" >>notes"}`
}

// builtSite returns a site of a project without a registry whose image is
// built from the working tree, with the given hook entries. The operator
// machine has what a build needs, and the build itself appends the line
// "build" to the file notes.
func builtSite(t *testing.T, hooks ...string) *site {
	t.Helper()
	s := newSite(t, map[string]string{
		"Dockerfile": "FROM scratch\n",
		"starshift.yaml": "version: 1\nproject: shop\nimage: shop/app\nbuild: {source: working_tree, platforms: [linux/amd64]}\n" +
			"registry: {transfer: {image: \"registry@sha256:" + strings.Repeat("3", 64) + "\"}}\n" +
			"servers:\n  web1: {host: 192.0.2.11, user: deploy}\n" +
			"secrets:\n  token: {environment: SHOP_TOKEN}\n" +
			"services:\n  web: {command: [bin/web]}\n" +
			"hooks:\n  " + strings.Join(hooks, "\n  ") + "\n",
	}, map[string]standInHost{addressWeb1: {}})
	tools := filepath.Join(s.client, toolsFolder)
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatalf("create the folder of the programs: got error %v, want none", err)
	}
	s.install(tools, programDocker)
	s.answer(dockerInOrder())
	s.env["PATH"] = strings.Join([]string{s.client, tools, os.Getenv("PATH")}, string(os.PathListSeparator))
	s.env["STARSHIFT_VERSION"] = "1.4.0"
	return s
}

// builds runs a command that builds and returns its result with the lines
// of the file notes, which it removes.
func (s *site) builds(in invocation, build func(ctx context.Context) error) (result, []string) {
	s.t.Helper()
	return s.buildsTo(in, build, &bytes.Buffer{})
}

// buildsTo does what builds does, with the given standard output.
func (s *site) buildsTo(in invocation, build func(ctx context.Context) error, stdout standardOutput) (result, []string) {
	s.t.Helper()
	notes := filepath.Join(s.project, "notes")
	in.build = func(ctx context.Context, _ buildRequest) (string, error) {
		file, err := os.OpenFile(notes, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // A file of the project of the test.
		if err != nil {
			return "", err
		}
		if _, err := file.WriteString("build\n"); err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
		if build != nil {
			return builtImage, build(ctx)
		}
		return builtImage, nil
	}
	got := s.runTo(in, stdout)
	content, err := os.ReadFile(notes) //nolint:gosec // A file of the project of the test.
	if errors.Is(err, os.ErrNotExist) {
		return got, nil
	}
	if err != nil {
		s.t.Fatalf("read the notes: got error %v, want none", err)
	}
	if err := os.Remove(notes); err != nil {
		s.t.Fatalf("remove the notes: got error %v, want none", err)
	}
	return got, strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// The command build runs pre-build before the build, post-build on the
// local image and finally at the end, each with the values of the build,
// and no hook point of a deployment (case HKS-004-1). The image has no
// release digest at post-build.
//
// Spec: HKS-004, HKS-007, HKS-016, IMG-022, IMG-024
func TestBuild_HookPoints(t *testing.T) {
	variables := []string{"COMMAND", "VERSION", "SOURCE_DIR", "IMAGE", "IMAGES", "IMAGE_PLATFORMS", "IMAGE_DIGEST", "RELEASE", "OUTCOME"}
	var hooks []string
	for _, point := range []string{"pre-build", "post-build", "pre-deploy", "pre-switch", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally"} {
		hooks = append(hooks, point+": ["+noting(variables...)+"]")
	}
	s := builtSite(t, hooks...)
	got, notes := s.builds(invocation{args: []string{"build", "--output", "json"}}, nil)
	if got.class != exit.Success {
		t.Fatalf("build: got the class %d, want 0\n%s", got.class, got.stderr)
	}
	want := []string{
		"pre-build|build|1.4.0|" + s.project + "||||||",
		"build",
		"post-build|build|1.4.0||" + builtImage + "|" + builtImage + "|linux/amd64|||",
		"finally|build|1.4.0||" + builtImage + "|" + builtImage + "|linux/amd64|||succeeded",
	}
	if !slices.Equal(notes, want) {
		t.Errorf("order and values:\n got %q\nwant %q", notes, want)
	}
	for _, entry := range []string{"pre-build", "post-build", "finally"} {
		if !strings.Contains(got.stdout, `"hook_point": "`+entry+`"`) {
			t.Errorf("document: got no result of %s in\n%s", entry, got.stdout)
		}
	}
	if count := strings.Count(got.stdout, `"hook_point"`); count != 3 {
		t.Errorf("document: got %d results, want 3", count)
	}
	s.onlyQueries()
}

// What fails in a run that builds ends the command, and on-failure and
// finally run with the phase or the hook point at which it failed. After
// a failure no later step runs: no build after pre-build, no post-build
// after the build. The exit status of an entry is never that of the
// command.
//
// Spec: HKS-004, HKS-008, HKS-012, HKS-013, HKS-014, IMG-024, SCT-013
func TestBuild_Failures(t *testing.T) {
	closing := []string{"on-failure: [" + noting("OUTCOME", "EXIT_CODE", "FAILED_PHASE") + "]", "finally: [" + noting("OUTCOME", "EXIT_CODE", "FAILED_PHASE") + "]"}
	ends := func(state string) []string { return []string{"on-failure|" + state, "finally|" + state} }
	tests := []struct {
		name    string
		hooks   []string
		args    []string
		prepare func(s *site)
		build   func(ctx context.Context) error
		class   exit.Class
		code    exit.Code
		want    []string
	}{
		{
			name: "pre_build", hooks: []string{`pre-build: [{run: "exit 3"}]`, "post-build: [" + noting() + "]"},
			class: exit.Failed, code: exit.HookFailed, want: ends("failed|1|pre-build"),
		},
		{
			name: "post_build", hooks: []string{"pre-build: [" + noting() + "]", `post-build: [{run: "exit 2"}]`},
			class: exit.Failed, code: exit.HookFailed, want: append([]string{"pre-build", "build"}, ends("failed|1|post-build")...),
		},
		{
			name: "build", hooks: []string{"post-build: [" + noting() + "]"},
			build: func(context.Context) error { return errors.New("the stage 2 failed") },
			class: exit.Failed, code: exit.BuildFailed, want: append([]string{"build"}, ends("failed|1|build")...),
		},
		{
			name: "missing_prerequisite", hooks: []string{"pre-build: [" + noting() + "]"},
			prepare: func(s *site) {
				s.answer(*dockerInOrder().changed(func(a *dockerAnswers) { a.Engine = "" }))
			},
			class: exit.Refused, code: exit.BuildPrerequisite, want: ends("refused|4|validate"),
		},
		{
			name: "secret_of_post_build", hooks: []string{"pre-build: [" + noting() + "]", `post-build: [{run: "true", secrets: [token]}]`},
			class: exit.Refused, code: exit.SecretSourceMissing, want: ends("refused|4|build"),
		},
		{
			name: "secret_that_is_no_variable", hooks: []string{"pre-build: [" + noting() + "]", `post-build: [{run: "true", secrets: [token]}]`},
			prepare: func(s *site) { s.env["SHOP_TOKEN"] = strings.Repeat("a", 65<<10) },
			class:   exit.Refused, code: exit.SecretNotDeliverable, want: ends("refused|4|build"),
		},
		{
			name: "time_limit", hooks: []string{"post-build: [" + noting() + "]"}, args: []string{"--timeout", "2s"},
			build: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
			class: exit.Failed, code: exit.TimeoutInvocation, want: append([]string{"build"}, ends("failed|1|build")...),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := builtSite(t, append(slices.Clone(tt.hooks), closing...)...)
			if tt.prepare != nil {
				tt.prepare(s)
			}
			got, notes := s.builds(invocation{args: append([]string{"build"}, tt.args...)}, tt.build)
			if got.class != tt.class || codeOf(got.err) != string(tt.code) {
				t.Errorf("build: got the class %d and the code %q, want %d and %q\n%s", got.class, codeOf(got.err), tt.class, tt.code, got.stderr)
			}
			if !slices.Equal(notes, tt.want) {
				t.Errorf("steps:\n got %q\nwant %q", notes, tt.want)
			}
			s.onlyQueries()
		})
	}
}

// A signal during the build ends it, and on-failure and finally run with
// the outcome interrupted.
//
// Spec: HKS-014, CLI-032
func TestBuild_Interrupted(t *testing.T) {
	s := builtSite(t, "post-build: ["+noting()+"]", "on-failure: ["+noting("OUTCOME", "EXIT_CODE", "FAILED_PHASE")+"]", "finally: ["+noting("OUTCOME")+"]")
	ready := make(chan struct{})
	got, notes := s.builds(invocation{args: []string{"build"}, signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready}}, func(ctx context.Context) error {
		close(ready)
		<-ctx.Done()
		return ctx.Err()
	})
	if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
		t.Errorf("build: got the class %d and the code %q, want 130 and interrupted.signal\n%s", got.class, codeOf(got.err), got.stderr)
	}
	if want := []string{"build", "on-failure|interrupted|130|build", "finally|interrupted"}; !slices.Equal(notes, want) {
		t.Errorf("steps: got %q, want %q", notes, want)
	}
}

// A deployment that builds runs its hook points as the command build
// does. A pre-switch entry with in: release is refused before anything is
// built and so before anything is published, because the operation does
// not run it in this version.
//
// Spec: HKS-004, IMG-024
func TestDeploy_BuildWithPreSwitch(t *testing.T) {
	s := builtSite(t, "pre-build: ["+noting()+"]", `pre-switch: [{run: "true"}, {name: migrate, run: "true", in: release, service: web}]`)
	got, notes := s.builds(invocation{args: []string{"deploy"}, env: isolated()}, nil)
	if got.class != exit.Refused || codeOf(got.err) != string(exit.DeployNotBuilt) || !strings.Contains(got.stderr, "the pre-switch entry migrate, which runs in a container of the new release") {
		t.Errorf("deploy: got the class %d and\n%s\nwant 4 and the entry named", got.class, got.stderr)
	}
	if len(notes) != 0 || len(s.contacted()) != 0 {
		t.Errorf("deploy: got the steps %q and the servers %v contacted, want neither", notes, s.contacted())
	}
	// Neither a build nor a publication was started: no such phase is
	// reported, and the docker program did not run at all.
	for _, phase := range []string{"build", "check", "publish"} {
		if strings.Contains(got.stderr, phase+": started") {
			t.Errorf("deploy: got the phase %s started in\n%s\nwant none", phase, got.stderr)
		}
	}
	if starts := s.dockerStarts(); len(starts) != 0 {
		t.Errorf("starts of the docker program: got %q, want none", queriesOf(starts))
	}
}

// A missing prerequisite is reported after the output has begun, and the
// entries of on-failure and finally run for it. With JSON output standard
// output still holds exactly one document, with the error; the progress
// and the output of the entries are on standard error.
//
// Spec: CLI-016, CLI-023, HKS-013
func TestBuild_MissingPrerequisiteIsOneDocument(t *testing.T) {
	for _, command := range []string{"build", "deploy"} {
		t.Run(command, func(t *testing.T) {
			s := builtSite(t, `on-failure: [{run: "echo cleaned up"}]`, "finally: ["+noting("OUTCOME")+"]")
			s.answer(*dockerInOrder().changed(func(a *dockerAnswers) { a.Engine = "" }))
			got, notes := s.builds(invocation{args: []string{command, "--output", "json"}, env: isolated()}, nil)
			doc := decode(t, got.stdout)
			errs, _ := doc["errors"].([]any)
			if got.class != exit.Refused || doc["exit_class"] != float64(exit.Refused) || len(errs) != 1 {
				t.Errorf("%s: got the class %d and the document\n%s\nwant the class 4 and one error", command, got.class, got.stdout)
			}
			if !strings.Contains(got.stderr, "cleaned up") || !slices.Equal(notes, []string{"finally|refused"}) {
				t.Errorf("%s: got the notes %q and\n%s\nwant on-failure and finally to have run", command, notes, got.stderr)
			}
		})
	}
}

// The result of a build is written after on-failure and finally, because
// it holds their entries. Where it cannot be written, finally has run with
// the outcome that the build had before, on-failure does not run for it,
// and the command ends with the exit class 1. A build that had failed
// keeps its error and its class (case HKS-013-8).
//
// Spec: CLI-028, HKS-013
func TestBuild_ResultThatCannotBeWritten(t *testing.T) {
	hooks := []string{"on-failure: [" + noting("OUTCOME", "EXIT_CODE") + "]", "finally: [" + noting("OUTCOME", "EXIT_CODE") + "]"}
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			s := builtSite(t, hooks...)
			got, notes := s.buildsTo(invocation{args: []string{"build", "--output", form}}, nil, &fullDisk{})
			if got.class != exit.Failed || codeOf(got.err) != string(exit.OutputNotWritten) || !strings.Contains(got.stderr, "was built and was not published") {
				t.Errorf("build: got the class %d, the code %q and\n%s\nwant 1, output.not_written and what was built", got.class, codeOf(got.err), got.stderr)
			}
			if want := []string{"build", "finally|succeeded|0"}; !slices.Equal(notes, want) {
				t.Errorf("steps: got %q, want %q", notes, want)
			}
		})
	}
	t.Run("failed_build", func(t *testing.T) {
		s := builtSite(t, hooks...)
		got, notes := s.buildsTo(invocation{args: []string{"build", "--output", "json"}}, func(context.Context) error { return errors.New("the stage 2 failed") }, &fullDisk{})
		if got.class != exit.Failed || codeOf(got.err) != string(exit.BuildFailed) || !strings.Contains(got.stderr, "("+string(exit.OutputNotWritten)+")") {
			t.Errorf("build: got the class %d, the code %q and\n%s\nwant 1, build.failed and the result that could not be written", got.class, codeOf(got.err), got.stderr)
		}
		if want := []string{"build", "on-failure|failed|1", "finally|failed|1"}; !slices.Equal(notes, want) {
			t.Errorf("steps: got %q, want %q", notes, want)
		}
	})
}
