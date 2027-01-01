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
	Permissions *map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		Permissions *map[string]string `yaml:"permissions"`
		Uses        string             `yaml:"uses"`
		Steps       []struct {
			Uses string `yaml:"uses"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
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
// that does not state its permissions, and a permission to write that the
// table does not name. used collects the entries of the table that were
// needed.
func checkWorkflow(name, text string, writes map[string]string, used map[string]bool) ([]string, error) {
	var w workflow
	if err := yaml.Unmarshal([]byte(text), &w); err != nil {
		return nil, err
	}
	var problems []string
	if w.Permissions == nil || len(*w.Permissions) > 0 {
		problems = append(problems, "the workflow does not begin with no permission at all (permissions: {})")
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
