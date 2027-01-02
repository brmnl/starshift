package rules

import (
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// The tests of this file check what the repository itself states about
// the security process of the project (docs/spec/16-security.md, section
// 8): the security policy, the workflow files and the configuration of
// the updates of dependencies.

// securityPolicy is the file of the security policy.
const securityPolicy = "SECURITY.md"

// repositoryFile returns the content of a file of the repository.
func repositoryFile(t *testing.T, name string) string {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(moduleRoot), name)
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	return string(content)
}

// The security policy states what SEC-028 lists, and how reports are
// handled (SEC-029). Whether the named channel accepts a report is a
// setting of the repository, which no test of the source can see.
//
// Spec: SEC-028, SEC-029
func TestSecurityPolicy_StatesWhatTheSpecificationLists(t *testing.T) {
	text := strings.Join(strings.Fields(repositoryFile(t, securityPolicy)), " ")
	for name, want := range map[string]string{
		"private_channel":         "https://github.com/brmnl/starshift/security/advisories/new",
		"no_public_issue":         "Do not open a public issue",
		"supported_versions":      "Security fixes are released for the latest minor version",
		"best_effort":             "Reports are handled on a best-effort basis",
		"no_guarantee":            "no response time, fix or release date is guaranteed",
		"no_promise":              "no promise that `starshift` is free of vulnerabilities",
		"coordinated_disclosure":  "Disclosure is coordinated with the reporter",
		"publication_of_fixes":    "Fixes are published as a new release together with a security advisory",
		"content_of_the_advisory": "names the affected versions, the fixed version, the severity and what users need to do",
		"image_of_the_ingress":    "names the precise tag of the image and `starshift ingress upgrade`",
		"no_bounty":               "does not run a bug bounty programme and takes part in none",
		"no_reward":               "they are not rewarded",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, want) {
				t.Errorf("%s: got no text %q, want it", securityPolicy, want)
			}
		})
	}
	// The policy names no deadline and no address of a person.
	if found := regexp.MustCompile(`(?i)\b(?:\d+|one|two|three|seven|ten|thirty|ninety)[ -](?:business |working )?(?:hours?|days?|weeks?|months?)\b`).FindString(text); found != "" {
		t.Errorf("%s: got the deadline %q, want none", securityPolicy, found)
	}
	if found := regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.]+`).FindString(text); found != "" {
		t.Errorf("%s: got the address %q, want the private channel of the repository only", securityPolicy, found)
	}
}

// workflow is what the checks read of a workflow file.
type workflow struct {
	On          any                `yaml:"on"`
	Permissions *map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		If          string             `yaml:"if"`
		Environment any                `yaml:"environment"`
		Permissions *map[string]string `yaml:"permissions"`
		Uses        string             `yaml:"uses"`
		Steps       []struct {
			Uses string `yaml:"uses"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// events returns the names of the events for which a workflow runs: the
// value of the key "on" as one name, a list of names or a mapping.
func (w workflow) events() []string {
	var names []string
	switch on := w.On.(type) {
	case string:
		names = append(names, on)
	case []any:
		for _, name := range on {
			names = append(names, fmt.Sprint(name))
		}
	case map[string]any:
		for name := range on {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// writePermissions returns the permissions to write that a job of a
// workflow has, as "file: job: permission", each with its reason. Every
// other job only reads.
func writePermissions() map[string]string {
	return map[string]string{
		"codeql.yml: analyze: security-events":       "the job uploads the findings of the code analysis to the repository",
		"scorecard.yml: analysis: security-events":   "the job uploads the findings of the check of the repository",
		"scorecard.yml: analysis: id-token":          "the job publishes its result with the identity of the workflow; it signs no file of a release",
		"ingress-image.yml: tag: actions":            "the run of a tag of the switch module starts the run of the main branch, which alone signs with the identity of DST-043",
		"ingress-image.yml: publish: packages":       "the publishing job of the image pipeline pushes the image of the ingress and moves the tag of its line (DST-044)",
		"ingress-image.yml: publish: id-token":       "the publishing job of the image pipeline signs the digest of the image with the identity of the workflow on the main branch (DST-043)",
		"ingress-image.yml: publish: attestations":   "the publishing job of the image pipeline stores the provenance and the bill of materials of the image (DST-043)",
		"ingress-image.yml: report: issues":          "a failure of the image pipeline is recorded as an issue that names the change, the failed step and the run (DST-044)",
		"dependabot-merge.yml: merge: contents":      "an update of Dependabot that passes the gates G1 to G3 is merged without a person once the gates G4 to G8 among the required checks passed (DST-044)",
		"dependabot-merge.yml: merge: pull-requests": "the same job turns on the automatic merge of that pull request, and takes it back when a later commit fails a gate",
		"dependabot-merge.yml: merge: issues":        "a failed gate of an update of Dependabot is recorded as an issue that names the gate (DST-044)",
		"ci.yml: ingress-report: issues":             "a failed gate among G4 to G8 of an update of Dependabot is recorded as an issue that names the gate (DST-044)",
		"release.yml: sign: id-token":                "the release pipeline signs checksums.txt and the provenance with the identity of the workflow at the tag (DST-004, DST-006)",
		"release.yml: sign: attestations":            "the same job stores the provenance of every archive and bill of materials (DST-006)",
		"release.yml: publish: contents":             "the publishing job of the release pipeline creates the release with its files and publishes it (DST-002, DST-009)",
	}
}

// pinnedStep is the form of a step of a third party: the repository of
// the action and the hash of a commit.
var pinnedStep = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

// checkWorkflow returns what a workflow file does against SEC-031: a step
// of a third party that is named by a tag or a branch, a workflow or a job
// that does not state its permissions, a permission to write that the
// table does not name, and the event pull_request_target, which runs the
// workflow of the base branch with the token and the secrets of the
// repository for a pull request from any fork. used collects the entries
// of the table that were needed.
func checkWorkflow(name, text string, writes map[string]string, used map[string]bool) ([]string, error) {
	var w workflow
	if err := yaml.Unmarshal([]byte(text), &w); err != nil {
		return nil, err
	}
	var problems []string
	if w.Permissions == nil || len(*w.Permissions) > 0 {
		problems = append(problems, "the workflow does not begin with no permission at all (permissions: {})")
	}
	if slices.Contains(w.events(), "pull_request_target") {
		problems = append(problems, "the workflow runs for the event pull_request_target")
	}
	for job, held := range w.Jobs {
		if held.Permissions == nil {
			problems = append(problems, "the job "+job+" does not state its permissions")
		} else {
			for permission, access := range *held.Permissions {
				entry := name + ": " + job + ": " + permission
				switch {
				case access == "read" || access == "none":
				case access == "write" && writes[entry] != "":
					used[entry] = true
				default:
					problems = append(problems, fmt.Sprintf("the job %s has the permission %s: %s, which the table of the permissions does not name", job, permission, access))
				}
			}
		}
		steps := []string{held.Uses}
		for _, step := range held.Steps {
			steps = append(steps, step.Uses)
		}
		for _, uses := range steps {
			if uses != "" && !strings.HasPrefix(uses, "./") && !pinnedStep.MatchString(uses) {
				problems = append(problems, "the job "+job+" uses "+uses+", which is not the hash of a commit")
			}
		}
	}
	slices.Sort(problems)
	return problems, nil
}

// Spec: SEC-031
func TestWorkflows_ArePinnedAndHoldTheirPermissionsOnly(t *testing.T) {
	names, err := fs.Glob(os.DirFS(moduleRoot), ".github/workflows/*")
	if err != nil || len(names) == 0 {
		t.Fatalf("workflow files: got %q and error %v, want the files", names, err)
	}
	used := map[string]bool{}
	for _, name := range names {
		problems, err := checkWorkflow(strings.TrimPrefix(name, ".github/workflows/"), repositoryFile(t, name), writePermissions(), used)
		if err != nil {
			t.Errorf("read %s: got error %v, want none", name, err)
		}
		for _, problem := range problems {
			t.Errorf("%s: %s", name, problem)
		}
	}
	for entry := range writePermissions() {
		if !used[entry] {
			t.Errorf("table of the permissions: got the entry %q, which no workflow needs, want it removed", entry)
		}
	}
}

// Spec: SEC-031
func TestCheckWorkflow(t *testing.T) {
	const pinned = "actions/checkout@0123456789abcdef0123456789abcdef01234567"
	good := "permissions: {}\njobs:\n  a:\n    permissions: {contents: read}\n    steps: [{uses: " + pinned + "}, {run: make}, {uses: ./local}]\n"
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "pinned_and_reading", text: good},
		{name: "listed_permission", text: strings.Replace(good, "contents: read", "contents: write", 1) + "  # listed\n"},
		{name: "tag", text: strings.Replace(good, pinned, "actions/checkout@v7", 1), want: []string{"the job a uses actions/checkout@v7, which is not the hash of a commit"}},
		{name: "reusable_workflow_by_branch", text: "permissions: {}\njobs: {a: {permissions: {}, uses: other/repo/.github/workflows/x.yml@main}}\n", want: []string{"the job a uses other/repo/.github/workflows/x.yml@main, which is not the hash of a commit"}},
		{name: "no_permissions", text: "jobs: {a: {steps: [{run: make}]}}\n", want: []string{"the job a does not state its permissions", "the workflow does not begin with no permission at all (permissions: {})"}},
		{name: "unlisted_permission", text: strings.Replace(good, "contents: read", "packages: write", 1), want: []string{"the job a has the permission packages: write, which the table of the permissions does not name"}},
		{name: "pull_request", text: "on: [push, pull_request]\n" + good},
		{name: "pull_request_target", text: "on: {push: {}, pull_request_target: {branches: [main]}}\n" + good, want: []string{"the workflow runs for the event pull_request_target"}},
		{name: "pull_request_target_alone", text: "on: pull_request_target\n" + good, want: []string{"the workflow runs for the event pull_request_target"}},
		{name: "pull_request_target_in_a_list", text: "on: [pull_request_target]\n" + good, want: []string{"the workflow runs for the event pull_request_target"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkWorkflow("x.yml", tt.text, map[string]string{"x.yml: a: contents": "a reason"}, map[string]bool{})
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkWorkflow: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
}

// releaseGuard is the condition of a job of the release workflow that runs
// for the push of a tag v* only, and never in a rehearsal of the pipeline
// on a pull request or on the schedule.
const releaseGuard = "github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v')"

// checkReleaseJobs returns what the release workflow does against the
// rehearsal of its pipeline (docs/spec/17-distribution-and-
// compatibility.md, DST-009): a rehearsal runs for a pull request and on a
// schedule and holds the permission to read the content at most, so every
// job that holds another permission or names an environment, which the
// jobs that sign, attest and publish do, carries releaseGuard as its
// condition, alone or followed by "&&" and a further condition. A
// condition with "||" could hold without the guard and does not count. The
// check reads the condition of the job itself: a job that runs after a
// guarded job only because it needs it counts as unguarded, since a
// condition such as always() lets it run when the guarded job is skipped.
func checkReleaseJobs(text string) ([]string, error) {
	var w workflow
	if err := yaml.Unmarshal([]byte(text), &w); err != nil {
		return nil, err
	}
	var problems []string
	for _, event := range []string{"pull_request", "schedule"} {
		if !slices.Contains(w.events(), event) {
			problems = append(problems, "the pipeline is not rehearsed for the event "+event)
		}
	}
	for job, held := range w.Jobs {
		var beyond []string
		if held.Environment != nil {
			beyond = append(beyond, fmt.Sprintf("the environment %v", held.Environment))
		}
		if held.Permissions != nil {
			for permission, access := range *held.Permissions {
				if access != "none" && (permission != "contents" || access != "read") {
					beyond = append(beyond, "the permission "+permission+": "+access)
				}
			}
		}
		if len(beyond) == 0 || guardedForATag(held.If) {
			continue
		}
		slices.Sort(beyond)
		problems = append(problems, fmt.Sprintf("the job %s holds %s and can run in a rehearsal: its condition is %q, not %q", job, strings.Join(beyond, " and "), held.If, releaseGuard))
	}
	slices.Sort(problems)
	return problems, nil
}

// guardedForATag reports whether the condition of a job holds only for the
// push of a tag v*.
func guardedForATag(condition string) bool {
	condition = strings.TrimSpace(condition)
	if inner, found := strings.CutPrefix(condition, "${{"); found {
		inner, found = strings.CutSuffix(inner, "}}")
		if !found {
			return false
		}
		condition = strings.TrimSpace(inner)
	}
	if strings.Contains(condition, "||") {
		return false
	}
	rest, found := strings.CutPrefix(condition, releaseGuard)
	return found && (rest == "" || strings.HasPrefix(rest, " && "))
}

// A job of the release workflow that signs, attests or publishes runs only
// for the push of a tag v*: no rehearsal on a pull request or on the
// schedule reaches it.
//
// Spec: DST-009, SEC-031
func TestReleaseWorkflow_SignsAndPublishesForATagOnly(t *testing.T) {
	const name = ".github/workflows/release.yml"
	problems, err := checkReleaseJobs(repositoryFile(t, name))
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	for _, problem := range problems {
		t.Errorf("%s: %s", name, problem)
	}
}

// Spec: DST-009, SEC-031
func TestCheckReleaseJobs(t *testing.T) {
	const (
		on      = "on: {push: {tags: [\"v*\"]}, pull_request: {branches: [main]}, schedule: [{cron: \"41 3 * * 1\"}]}\n"
		guarded = "if: " + releaseGuard + "\n"
		signs   = "permissions: {contents: read, id-token: write}\n"
	)
	job := func(lines ...string) string {
		return on + "jobs:\n  sign:\n    " + strings.Join(lines, "    ")
	}
	unguarded := func(held, condition string) string {
		return fmt.Sprintf("the job sign holds %s and can run in a rehearsal: its condition is %q, not %q", held, condition, releaseGuard)
	}
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "reads_only", text: job("permissions: {contents: read}\n")},
		{name: "no_permission", text: job("permissions: {}\n")},
		{name: "none", text: job("permissions: {id-token: none}\n")},
		{name: "guarded", text: job(guarded, signs)},
		{name: "guarded_in_an_expression", text: job("if: ${{ "+releaseGuard+" }}\n", signs)},
		{name: "guarded_and_more", text: job("if: "+releaseGuard+" && always()\n", signs)},
		{name: "guarded_environment", text: job(guarded, "environment: release\n", "permissions: {contents: read}\n")},
		{name: "unguarded", text: job(signs), want: []string{unguarded("the permission id-token: write", "")}},
		{
			name: "environment", text: job("environment: {name: release}\n", "permissions: {contents: read}\n"),
			want: []string{unguarded("the environment map[name:release]", "")},
		},
		{
			name: "reads_more_than_the_content", text: job("permissions: {contents: read, attestations: read}\n"),
			want: []string{unguarded("the permission attestations: read", "")},
		},
		{
			name: "writes_the_content", text: job("if: github.ref_type == 'tag'\n", "permissions: {contents: write}\n"),
			want: []string{unguarded("the permission contents: write", "github.ref_type == 'tag'")},
		},
		{
			name: "guard_or_else", text: job("if: "+releaseGuard+" || github.event_name == 'schedule'\n", signs),
			want: []string{unguarded("the permission id-token: write", releaseGuard+" || github.event_name == 'schedule'")},
		},
		{
			name: "guard_later", text: job("if: always() && "+releaseGuard+"\n", signs),
			want: []string{unguarded("the permission id-token: write", "always() && "+releaseGuard)},
		},
		{
			name: "guard_with_a_suffix", text: job("if: \""+releaseGuard+"x\"\n", signs),
			want: []string{unguarded("the permission id-token: write", releaseGuard+"x")},
		},
		{
			name: "no_rehearsal", text: "on: {push: {tags: [\"v*\"]}}\njobs: {}\n",
			want: []string{"the pipeline is not rehearsed for the event pull_request", "the pipeline is not rehearsed for the event schedule"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkReleaseJobs(tt.text)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkReleaseJobs: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
}

// checkRequiredCheck returns what keeps a required check from reporting
// for every pull request: a filter of the events by paths, which leaves the
// check without a result, so that the pull request cannot be merged; a job
// of the check that does not run whatever its needs ended with; and a job
// of the check that does not wait on one of the jobs in needed: the job that
// decides which jobs a pull request of documentation only skips, so that a
// failure of that job would pass unseen, and the jobs that are gates of the
// check.
func checkRequiredCheck(text, job string, needed ...string) ([]string, error) {
	var w struct {
		On   any `yaml:"on"`
		Jobs map[string]struct {
			If    string `yaml:"if"`
			Needs any    `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(text), &w); err != nil {
		return nil, err
	}
	var problems []string
	if events, ok := w.On.(map[string]any); ok {
		for event, settings := range events {
			filters, _ := settings.(map[string]any)
			for _, filter := range []string{"paths", "paths-ignore"} {
				if _, found := filters[filter]; found {
					problems = append(problems, "the event "+event+" is filtered by "+filter)
				}
			}
		}
	}
	held, found := w.Jobs[job]
	switch {
	case !found:
		problems = append(problems, "the workflow has no job "+job)
	case len(needed) == 0:
	default:
		if strings.TrimSpace(held.If) != "always()" {
			problems = append(problems, fmt.Sprintf("the job %s has the condition %q, not always()", job, held.If))
		}
		var needs []string
		switch value := held.Needs.(type) {
		case string:
			needs = append(needs, value)
		case []any:
			for _, need := range value {
				needs = append(needs, fmt.Sprint(need))
			}
		}
		for _, want := range needed {
			if !slices.Contains(needs, want) {
				problems = append(problems, "the job "+job+" does not need the job "+want)
			}
		}
	}
	slices.Sort(problems)
	return problems, nil
}

// The required checks report for every pull request, one that changes
// documentation only included.
func TestRequiredChecks_ReportForEveryPullRequest(t *testing.T) {
	// The workflows whose jobs the ruleset of the main branch requires
	// (docs/plans/0001-first-release.md, "Repository settings"), each with
	// the job of the required check and the jobs that it needs: first the
	// job from which it learns whether a pull request changes documentation
	// only, then gates: the three jobs that run the checks of "make check",
	// and the one for macOS (DST-020).
	requiredChecks := map[string][]string{
		"ci.yml":        {"required", "changes", "check", "test", "test-long", "macos"},
		"pr-policy.yml": {"policy"},
	}
	for file, jobs := range requiredChecks {
		name := ".github/workflows/" + file
		problems, err := checkRequiredCheck(repositoryFile(t, name), jobs[0], jobs[1:]...)
		if err != nil {
			t.Fatalf("read %s: got error %v, want none", name, err)
		}
		for _, problem := range problems {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

func TestCheckRequiredCheck(t *testing.T) {
	const jobs = "jobs:\n  changes: {}\n  required: {if: always(), needs: [changes, check]}\n"
	tests := []struct {
		name  string
		text  string
		gates []string
		want  []string
	}{
		{name: "every_pull_request", text: "on: {pull_request: {}, push: {branches: [main]}}\n" + jobs},
		{name: "events_as_a_list", text: "on: [pull_request, push]\n" + jobs},
		{name: "paths", text: "on: {pull_request: {paths: [\"**.go\"]}}\n" + jobs, want: []string{"the event pull_request is filtered by paths"}},
		{name: "paths_ignore", text: "on: {pull_request: {paths-ignore: [\"docs/**\"]}, push: {paths-ignore: [\"docs/**\"]}}\n" + jobs, want: []string{"the event pull_request is filtered by paths-ignore", "the event push is filtered by paths-ignore"}},
		{name: "no_job", text: "on: pull_request\njobs: {changes: {}}\n", want: []string{"the workflow has no job required"}},
		{name: "not_always", text: "on: pull_request\njobs: {required: {needs: changes}}\n", want: []string{"the job required has the condition \"\", not always()"}},
		{name: "one_need", text: "on: pull_request\njobs: {required: {if: always(), needs: changes}}\n"},
		{name: "without_the_decision", text: "on: pull_request\njobs: {required: {if: always(), needs: [check]}}\n", want: []string{"the job required does not need the job changes"}},
		{name: "without_a_gate", text: "on: pull_request\n" + jobs, gates: []string{"check", "macos"}, want: []string{"the job required does not need the job macos"}},
		{name: "with_the_gates", text: "on: pull_request\njobs: {required: {if: always(), needs: [changes, check, macos]}}\n", gates: []string{"check", "macos"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkRequiredCheck(tt.text, "required", append([]string{"changes"}, tt.gates...)...)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkRequiredCheck: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
}

// aurJob is the one job of the release workflow that connects to the Arch
// User Repository, the one server outside GitHub that a runner reaches
// (docs/spec/17-distribution-and-compatibility.md, DST-010).
const aurJob = "aur-publish"

// secretReference is a reference to a secret of the repository or of an
// environment, other than the token of the run.
var secretReference = regexp.MustCompile(`secrets\.(\w+)`)

// checkChannelJobs returns what the release workflow does against the
// rule of its channels outside GitHub (DST-010): a job that reads a
// secret other than the token of the run names the environment "release"
// and carries releaseGuard, so that the credentials of the channels exist
// only for a tag v* of the main branch; and only the job aurJob names the
// host aur.archlinux.org. The check reads the text of each job, comments
// excluded.
func checkChannelJobs(text string) ([]string, error) {
	var w struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(text), &w); err != nil {
		return nil, err
	}
	var problems []string
	for job, held := range w.Jobs {
		body, err := yaml.Marshal(held)
		if err != nil {
			return nil, err
		}
		var secrets []string
		for _, m := range secretReference.FindAllStringSubmatch(string(body), -1) {
			if m[1] != "GITHUB_TOKEN" && !slices.Contains(secrets, m[1]) {
				secrets = append(secrets, m[1])
			}
		}
		condition, _ := held["if"].(string)
		if len(secrets) > 0 && (held["environment"] != "release" || !guardedForATag(condition)) {
			slices.Sort(secrets)
			problems = append(problems, fmt.Sprintf("the job %s reads the secrets %s outside the environment \"release\" or without the condition %q", job, strings.Join(secrets, ", "), releaseGuard))
		}
		if strings.Contains(string(body), "aur.archlinux.org") && job != aurJob {
			problems = append(problems, "the job "+job+" names aur.archlinux.org, which only the job "+aurJob+" reaches")
		}
	}
	slices.Sort(problems)
	return problems, nil
}

// The credentials of the channels outside GitHub exist only in the jobs
// that run in the environment "release" for a tag v*, and only one job
// reaches the Arch User Repository.
//
// Spec: DST-010, SEC-031
func TestReleaseWorkflow_ChannelCredentials(t *testing.T) {
	const name = ".github/workflows/release.yml"
	text := repositoryFile(t, name)
	problems, err := checkChannelJobs(text)
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	for _, problem := range problems {
		t.Errorf("%s: %s", name, problem)
	}
	if !strings.Contains(text, "ssh://aur@aur.archlinux.org/starshift-bin.git") {
		t.Errorf("%s: got no push to the package starshift-bin, want the job %s", name, aurJob)
	}
}

// Spec: DST-010, SEC-031
func TestCheckChannelJobs(t *testing.T) {
	const guarded = "if: " + releaseGuard + "\n"
	job := func(name string, lines ...string) string {
		return "jobs:\n  " + name + ":\n    " + strings.Join(lines, "    ")
	}
	reads := "steps: [{run: push, env: {KEY: \"${{ secrets.AUR_SSH_KEY }}\"}}]\n"
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "guarded_in_the_environment", text: job("a", guarded, "environment: release\n", reads)},
		{name: "token_of_the_run", text: job("a", "steps: [{run: x, env: {T: \"${{ secrets.GITHUB_TOKEN }}\"}}]\n")},
		{name: "no_secret", text: job("a", "steps: [{run: make}]\n")},
		{
			name: "no_environment", text: job("a", guarded, reads),
			want: []string{`the job a reads the secrets AUR_SSH_KEY outside the environment "release" or without the condition "` + releaseGuard + `"`},
		},
		{
			name: "unguarded", text: job("a", "environment: release\n", reads),
			want: []string{`the job a reads the secrets AUR_SSH_KEY outside the environment "release" or without the condition "` + releaseGuard + `"`},
		},
		{name: "aur_in_its_job", text: job(aurJob, "steps: [{run: ssh-keyscan aur.archlinux.org}]\n")},
		{
			name: "aur_elsewhere", text: job("test", "steps: [{run: ssh-keyscan aur.archlinux.org}]\n"),
			want: []string{"the job test names aur.archlinux.org, which only the job " + aurJob + " reaches"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkChannelJobs(tt.text)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkChannelJobs: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
}

// The updates of the dependencies of starshift, of its tools and of the
// steps of the pipelines are proposed at least weekly and in groups. The
// module of the ingress image follows the releases of Caddy and is
// updated by its own rule (docs/plans/0003-switch-module-and-ingress-image.md).
//
// Spec: SEC-031
func TestUpdates_AreProposedWeeklyAndGrouped(t *testing.T) {
	const name = ".github/dependabot.yml"
	var settings struct {
		Updates []struct {
			Ecosystem string `yaml:"package-ecosystem"`
			Directory string `yaml:"directory"`
			Schedule  struct {
				Interval string `yaml:"interval"`
			} `yaml:"schedule"`
			Groups map[string]any `yaml:"groups"`
		} `yaml:"updates"`
	}
	if err := yaml.Unmarshal([]byte(repositoryFile(t, name)), &settings); err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	for _, want := range []string{"gomod /", "gomod /tools", "github-actions /"} {
		found := false
		for _, update := range settings.Updates {
			if update.Ecosystem+" "+update.Directory != want {
				continue
			}
			found = true
			if !slices.Contains([]string{"daily", "weekly"}, update.Schedule.Interval) || len(update.Groups) == 0 {
				t.Errorf("%s, %s: got the interval %s and %d groups, want grouped updates at least weekly", name, want, update.Schedule.Interval, len(update.Groups))
			}
		}
		if !found {
			t.Errorf("%s: got no entry for %s, want one", name, want)
		}
	}
}
