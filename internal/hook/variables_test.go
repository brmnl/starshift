package hook

import (
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/secret"
)

// everything returns a value in which every field is set, as a command
// holds it after a deployment in two batches that failed.
func everything() Variables {
	return Variables{
		Command:         "deploy",
		Operation:       operation,
		Project:         "shop",
		Environment:     "production",
		ConfigFile:      "/srv/app/starshift.yaml",
		StartedAt:       started(),
		Version:         "4f2a91c",
		SourceDir:       "/tmp/starshift-source-4f2a91c",
		Image:           "registry.test/shop@sha256:1111",
		Images:          []string{"registry.test/shop@sha256:1111", "registry.test/worker@sha256:2222"},
		ImagePlatforms:  []string{"linux/amd64", "linux/arm64"},
		ImageDigest:     "sha256:1111",
		Release:         "20261229-143015-3f9a1c2b",
		PreviousRelease: "20261228-170233-0d4e5f6c",
		PreviousVersion: "0d4e5f6",
		Servers:         []string{"web1", "web2", "web3"},
		Services:        []string{"web", "worker"},
		Batch: Batch{
			Index: 2, Count: 3, Servers: []string{"web2", "web3"}, Addresses: []string{"192.0.2.11", "2001:db8::12"},
			Outcome: "failed", Succeeded: []string{"web2"}, Failed: []string{"web3"}, Unknown: nil,
		},
		Outcome:             "failed",
		ExitCode:            exit.Partial,
		FailedPhase:         "rollout",
		ErrorMessage:        "the new container of web did not become ready",
		PreviousImageDigest: "sha256:0000",
	}
}

// valuesOf returns the variables of an entry by name.
func valuesOf(t *testing.T, v Variables, point Point, now time.Time) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, one := range v.of(point, Entry{ID: "entry-of-the-test"}, now, func(text string) string { return text }) {
		if _, twice := got[one.name]; twice {
			t.Errorf("variable %s: got it twice, want each variable once", one.name)
		}
		got[one.name] = one.value
	}
	return got
}

// Every entry receives every variable of the table of HKS-007, and a
// variable that has no value at the hook point is the empty string: the
// column "Has a value" decides, whatever the command knows. HKS-007-1,
// HKS-007-3, HKS-007-6 and the second half of HKS-007-7 at the level of
// the package.
//
// Spec: HKS-007
func TestVariables_ByHookPoint(t *testing.T) {
	always := map[string]string{
		"STARSHIFT_HOOK_NAME":    "entry-of-the-test",
		"STARSHIFT_COMMAND":      "deploy",
		"STARSHIFT_OPERATION_ID": operation,
		"STARSHIFT_PROJECT":      "shop",
		"STARSHIFT_ENVIRONMENT":  "production",
		"STARSHIFT_CONFIG_FILE":  "/srv/app/starshift.yaml",
		"STARSHIFT_STARTED_AT":   "2026-12-29T14:30:15Z",
		"STARSHIFT_VERSION":      "4f2a91c",
	}
	image := map[string]string{
		"STARSHIFT_IMAGE":           "registry.test/shop@sha256:1111",
		"STARSHIFT_IMAGES":          "registry.test/shop@sha256:1111 registry.test/worker@sha256:2222",
		"STARSHIFT_IMAGE_PLATFORMS": "linux/amd64,linux/arm64",
	}
	digest := map[string]string{"STARSHIFT_IMAGE_DIGEST": "sha256:1111"}
	targets := map[string]string{"STARSHIFT_SERVERS": "web1,web2,web3", "STARSHIFT_SERVICES": "web,worker"}
	release := map[string]string{
		"STARSHIFT_RELEASE":          "20261229-143015-3f9a1c2b",
		"STARSHIFT_PREVIOUS_RELEASE": "20261228-170233-0d4e5f6c",
		"STARSHIFT_PREVIOUS_VERSION": "0d4e5f6",
	}
	batch := map[string]string{
		"STARSHIFT_BATCH_INDEX": "2", "STARSHIFT_BATCH_COUNT": "3",
		"STARSHIFT_BATCH_SERVERS": "web2,web3", "STARSHIFT_BATCH_ADDRESSES": "192.0.2.11,2001:db8::12",
	}
	afterBatch := map[string]string{
		"STARSHIFT_BATCH_OUTCOME": "failed", "STARSHIFT_BATCH_SUCCEEDED": "web2", "STARSHIFT_BATCH_FAILED": "web3", "STARSHIFT_BATCH_UNKNOWN": "",
	}
	outcome := map[string]string{"STARSHIFT_OUTCOME": "failed", "STARSHIFT_DURATION_SECONDS": "754"}
	failure := map[string]string{
		"STARSHIFT_EXIT_CODE": "5", "STARSHIFT_FAILED_PHASE": "rollout",
		"STARSHIFT_ERROR_MESSAGE": "the new container of web did not become ready",
	}
	tests := []struct {
		point Point
		has   []map[string]string
	}{
		{point: PreBuild, has: []map[string]string{{"STARSHIFT_SOURCE_DIR": "/tmp/starshift-source-4f2a91c"}}},
		{point: PostBuild, has: []map[string]string{image}},
		{point: PreDeploy, has: []map[string]string{image, digest, targets, release}},
		{point: PreSwitch, has: []map[string]string{image, digest, targets, release}},
		{point: PreBatch, has: []map[string]string{image, digest, targets, release, batch}},
		{point: PostBatch, has: []map[string]string{image, digest, targets, release, batch, afterBatch}},
		{point: PostDeploy, has: []map[string]string{image, digest, targets, release, outcome}},
		{point: OnFailure, has: []map[string]string{image, digest, targets, release, batch, afterBatch, outcome, failure}},
		{point: Finally, has: []map[string]string{image, digest, targets, release, batch, afterBatch, outcome, failure}},
		{point: PreUpdate, has: []map[string]string{digest, targets, {"STARSHIFT_PREVIOUS_IMAGE_DIGEST": "sha256:0000"}}},
	}
	now := started().Add(12*time.Minute + 34*time.Second + 999*time.Millisecond)
	for _, tt := range tests {
		t.Run(string(tt.point), func(t *testing.T) {
			want := empty()
			maps.Copy(want, always)
			want["STARSHIFT_HOOK"] = string(tt.point)
			for _, part := range tt.has {
				maps.Copy(want, part)
			}
			got := valuesOf(t, everything(), tt.point, now)
			for _, name := range slices.Sorted(maps.Keys(want)) {
				if value, set := got[name]; !set || value != want[name] {
					t.Errorf("variable %s at %s: got %q (set: %t), want %q", name, tt.point, value, set, want[name])
				}
			}
			for name := range got {
				if _, wanted := want[name]; !wanted {
					t.Errorf("variable %s at %s: got it, want only the variables of HKS-007", name, tt.point)
				}
			}
		})
	}
}

// At finally the phase and the message of the failure have a value
// unless the command has succeeded, and the exit code always has one.
//
// Spec: HKS-007
func TestVariables_AtFinally(t *testing.T) {
	tests := []struct {
		outcome string
		class   exit.Class
		failed  bool
	}{
		{outcome: "succeeded", class: exit.Success},
		{outcome: "unchanged", class: exit.Success},
		{outcome: "failed", class: exit.Failed, failed: true},
		{outcome: "partial", class: exit.Partial, failed: true},
		{outcome: "interrupted", class: exit.Interrupted, failed: true},
	}
	for _, tt := range tests {
		t.Run(tt.outcome, func(t *testing.T) {
			v := everything()
			v.Outcome, v.ExitCode = tt.outcome, tt.class
			got := valuesOf(t, v, Finally, started())
			if got["STARSHIFT_OUTCOME"] != tt.outcome || got["STARSHIFT_EXIT_CODE"] != strconv.Itoa(int(tt.class)) {
				t.Errorf("outcome and exit code: got %q and %q, want %q and %d", got["STARSHIFT_OUTCOME"], got["STARSHIFT_EXIT_CODE"], tt.outcome, tt.class)
			}
			if has := got["STARSHIFT_FAILED_PHASE"] != "" && got["STARSHIFT_ERROR_MESSAGE"] != ""; has != tt.failed {
				t.Errorf("phase and message of the failure: got %q and %q, want a value: %t", got["STARSHIFT_FAILED_PHASE"], got["STARSHIFT_ERROR_MESSAGE"], tt.failed)
			}
		})
	}
}

// HKS-007-2 at the level of the package: on a first deployment the
// previous release is the empty string. The batch variables are empty
// without a batch, and at pre-batch the lists of the outcome are.
//
// Spec: HKS-007
func TestVariables_WithoutAValue(t *testing.T) {
	v := everything()
	v.PreviousRelease, v.PreviousVersion, v.Batch = "", "", Batch{}
	got := valuesOf(t, v, PostBatch, started())
	for _, name := range []string{
		"STARSHIFT_PREVIOUS_RELEASE", "STARSHIFT_PREVIOUS_VERSION", "STARSHIFT_BATCH_INDEX", "STARSHIFT_BATCH_COUNT",
		"STARSHIFT_BATCH_SERVERS", "STARSHIFT_BATCH_ADDRESSES", "STARSHIFT_BATCH_OUTCOME", "STARSHIFT_BATCH_SUCCEEDED",
	} {
		if value, set := got[name]; !set || value != "" {
			t.Errorf("variable %s: got %q (set: %t), want the empty string", name, value, set)
		}
	}
	before := valuesOf(t, everything(), PreBatch, started())
	if before["STARSHIFT_BATCH_INDEX"] != "2" || before["STARSHIFT_BATCH_OUTCOME"] != "" || before["STARSHIFT_BATCH_SUCCEEDED"] != "" {
		t.Errorf("batch variables at pre-batch: got the index %q, the outcome %q and the servers that succeeded %q, want 2 and two empty strings",
			before["STARSHIFT_BATCH_INDEX"], before["STARSHIFT_BATCH_OUTCOME"], before["STARSHIFT_BATCH_SUCCEEDED"])
	}
}

// The duration is in whole seconds since the start of the invocation,
// and the start is written in UTC.
//
// Spec: HKS-007
func TestVariables_Times(t *testing.T) {
	zone := time.FixedZone("test", 2*60*60)
	v := Variables{StartedAt: time.Date(2026, time.December, 29, 16, 30, 15, 987654321, zone)}
	tests := []struct {
		name    string
		elapsed time.Duration
		want    string
	}{
		{name: "below_one_second", elapsed: 999 * time.Millisecond, want: "0"},
		{name: "one_second", elapsed: time.Second, want: "1"},
		{name: "minutes", elapsed: 12*time.Minute + 34*time.Second + 999*time.Millisecond, want: "754"},
		{name: "clock_that_went_back", elapsed: -time.Minute, want: "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := valuesOf(t, v, Finally, v.StartedAt.Add(tt.elapsed))
			if got["STARSHIFT_DURATION_SECONDS"] != tt.want {
				t.Errorf("STARSHIFT_DURATION_SECONDS after %s: got %q, want %q", tt.elapsed, got["STARSHIFT_DURATION_SECONDS"], tt.want)
			}
			if got["STARSHIFT_STARTED_AT"] != "2026-12-29T14:30:15Z" {
				t.Errorf("STARSHIFT_STARTED_AT: got %q, want 2026-12-29T14:30:15Z", got["STARSHIFT_STARTED_AT"])
			}
		})
	}
}

// The error message is on one line, is valid text and has at most 1 KiB.
//
// Spec: HKS-007
func TestErrorMessage(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    string
	}{
		{name: "one_line", message: "the build failed", want: "the build failed"},
		{name: "several_lines", message: "first line\nsecond line\r\n\n third line\n", want: "first line second line  third line"},
		{name: "empty", message: "", want: ""},
		{name: "bytes_that_are_no_text", message: "name \xff\xfe of a file", want: "name � of a file"},
		{name: "nul_byte", message: "before\x00after", want: "before after"},
		{name: "exactly_the_limit", message: strings.Repeat("x", maxErrorMessage), want: strings.Repeat("x", maxErrorMessage)},
		{name: "above_the_limit", message: strings.Repeat("x", maxErrorMessage+1), want: strings.Repeat("x", maxErrorMessage)},
		{name: "character_at_the_limit", message: strings.Repeat("x", maxErrorMessage-1) + "ä" + "rest", want: strings.Repeat("x", maxErrorMessage-1)},
		{name: "character_before_the_limit", message: strings.Repeat("x", maxErrorMessage-2) + "ä" + "rest", want: strings.Repeat("x", maxErrorMessage-2) + "ä"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errorMessage(tt.message)
			if got != tt.want {
				t.Errorf("errorMessage: got %d bytes %q, want %d bytes %q", len(got), got, len(tt.want), tt.want)
			}
			if len(got) > maxErrorMessage || !utf8.ValidString(got) || strings.ContainsAny(got, "\n\r\x00") {
				t.Errorf("errorMessage: got %d bytes, valid: %t, want at most %d bytes of valid text on one line", len(got), utf8.ValidString(got), maxErrorMessage)
			}
		})
	}
}

// STARSHIFT_ERROR_MESSAGE passes through the filter for known secret
// values, also where the value spans the lines of the message.
//
// Spec: HKS-023, HKS-007
func TestVariables_ErrorMessageIsRedacted(t *testing.T) {
	const value = "s3cr3t-value-of-a-webhook-91c3"
	known := &secret.Set{}
	known.Add("chat_webhook", secret.New([]byte(value)))
	known.Add("deploy_key", secret.New([]byte("first-line-of-a-key\nsecond-line-of-a-key")))
	r := New(Options{Filter: func(out io.Writer) io.WriteCloser { return secret.NewFilter(out, known) }})
	v := Variables{
		Outcome:      "failed",
		ErrorMessage: "the request to https://chat.test/" + value + " failed\nwith the key first-line-of-a-key\nsecond-line-of-a-key",
	}
	var message string
	for _, one := range v.of(OnFailure, Entry{ID: "notify"}, started(), r.redact) {
		if one.name == "STARSHIFT_ERROR_MESSAGE" {
			message = one.value
		}
	}
	want := "the request to https://chat.test/" + secret.Redacted + " failed with the key " + secret.Redacted
	if message != want {
		t.Errorf("STARSHIFT_ERROR_MESSAGE: got %q, want %q", message, want)
	}
	// Without a filter the message is passed on as the caller gives it.
	if got := New(Options{}).redact("as it is"); got != "as it is" {
		t.Errorf("redact without a filter: got %q, want the text as it is", got)
	}
}
