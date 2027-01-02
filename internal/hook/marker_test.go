package hook

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// marker is a value that a test made up and that occurs nowhere else.
const marker = "MARKER-artificial-3c8e17a5-d4b9-made-up-by-a-test"

// otherMarker is the value of a secret that the entry does not name.
const otherMarker = "MARKER-artificial-9f04b2d6-71ac-of-another-secret"

// markerForms returns the forms in which the markers are searched for.
func markerForms() []string {
	var forms []string
	for _, value := range []string{marker, otherMarker} {
		forms = append(forms, value,
			base64.StdEncoding.EncodeToString([]byte(value)),
			base64.RawStdEncoding.EncodeToString([]byte(value)),
			base64.RawURLEncoding.EncodeToString([]byte(value)),
			// A part of the value that no other text of a test holds.
			value[len("MARKER-artificial-"):len("MARKER-artificial-")+13],
		)
	}
	return forms
}

// holdsMarker reports whether a text holds a form of a marker.
func holdsMarker(text string) bool {
	for _, form := range markerForms() {
		if strings.Contains(text, form) {
			return true
		}
	}
	return false
}

// The marker test: a secret value that is passed to an entry appears in
// no error text and in no result under any formatting verb and, with the
// filter for known secret values before the output, in no event, also
// when the entry prints the value, in parts, encoded or on both streams,
// and whatever the end of the entry is. HKS-023-1 at the level of the
// package.
//
// Spec: HKS-023, HKS-008, SCT-027, SEC-027
func TestRun_MarkerValueAppearsNowhere(t *testing.T) {
	tests := []struct {
		name  string
		point Point
		run   string
		// value is the value of the secret of the entry, and the marker
		// where it is empty.
		value string
		// end ends the entry when it has written the line "ready":
		// "timeout", "cancel", or nothing for an entry that ends by
		// itself.
		end string
		// missing states that the folder of the configuration file does
		// not exist.
		missing bool
		want    Status
		// lines are lines that the events hold.
		lines []string
		// received states that the entry wrote the value that it
		// received to the file received.
		received bool
	}{
		{
			name: "prints_the_value", run: `printf '%s' "$chat_webhook" >received; echo "posting to $chat_webhook"`,
			want: StatusSucceeded, lines: []string{"posting to [redacted]"}, received: true,
		},
		{
			name: "prints_the_value_on_both_streams_and_fails",
			run:  `echo "request to $chat_webhook failed" >&2; echo "tried $chat_webhook twice"; exit 3`,
			want: StatusFailed, lines: []string{"request to [redacted] failed", "tried [redacted] twice"},
		},
		{
			name: "prints_the_value_in_parts", run: `printf 'url=%s&again=%s\n' "$chat_webhook" "$chat_webhook" | dd bs=5 2>/dev/null`,
			want: StatusSucceeded, lines: []string{"url=[redacted]&again=[redacted]"},
		},
		{
			name: "prints_the_value_without_a_line_break", run: `printf '%s' "$chat_webhook"`,
			want: StatusSucceeded, lines: []string{"[redacted]"},
		},
		{
			name: "prints_the_encoded_value", run: `printf '%s' "$chat_webhook" | base64 | tr -d '\n'; echo`,
			want: StatusSucceeded, lines: []string{"[redacted]"},
		},
		{
			name: "prints_the_value_of_a_secret_that_it_does_not_name", run: `echo "found $COPY_OF_ANOTHER"`,
			want: StatusSucceeded, lines: []string{"found [redacted]"},
		},
		{
			name: "prints_the_value_and_times_out", run: "echo \"waiting for $chat_webhook\"\necho ready\nexec sleep 600", end: "timeout",
			want: StatusTimedOut, lines: []string{"waiting for [redacted]", "ready"},
		},
		{
			// The line "ready" comes from the child. Before the child runs
			// its own program it still has the trap of the shell, would
			// take the SIGTERM and live on.
			name: "prints_the_value_and_is_cancelled", run: "trap 'echo \"giving up on $chat_webhook\"; exit 1' TERM\nsh -c 'echo ready; exec sleep 600' &\nwait", end: "cancel",
			want: StatusCancelled, lines: []string{"ready", "giving up on [redacted]"},
		},
		{
			name: "error_message_of_the_command", point: OnFailure,
			run:  `printf '%s' "$STARSHIFT_ERROR_MESSAGE" >message; echo "failed: $STARSHIFT_ERROR_MESSAGE"`,
			want: StatusSucceeded, lines: []string{"failed: the request to https://chat.test/[redacted] was refused"},
		},
		{
			name: "value_that_cannot_be_delivered", run: "echo ran >ran", value: marker + "\x00",
			want: StatusFailed,
		},
		{
			name: "value_that_is_no_text", run: "echo ran >ran", value: marker + "\xff",
			want: StatusFailed,
		},
		{
			name: "entry_that_cannot_be_started", run: "echo ran", missing: true,
			want: StatusFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.filtered = true
			value := tt.value
			if value == "" {
				value = marker
			}
			p.resolved("chat_webhook", []byte(value))
			p.resolved("database_password", []byte(otherMarker))
			// A variable of the starshift process that holds the value
			// of another secret and is no source of a secret.
			p.set("COPY_OF_ANOTHER", otherMarker)
			if tt.missing {
				p.root = filepath.Join(p.root, "folder-that-does-not-exist")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tt.end {
			case "timeout":
				p.onLine("ready", p.byHand())
			case "cancel":
				p.onLine("ready", cancel)
			}
			point := tt.point
			if point == "" {
				point = PostDeploy
			}
			entry := local("notify", tt.run)
			entry.Secrets = []string{"chat_webhook"}
			entry.PassEnvironment = []string{"COPY_OF_ANOTHER"}
			variables := known(p)
			variables.Outcome = "failed"
			variables.ErrorMessage = "the request to https://chat.test/" + marker + " was refused"

			r := p.runner()
			result := r.RunPoint(ctx, point, []Entry{entry, local("later", "true")}, variables, place())
			if got := result.Entries[0].Status; got != tt.want {
				t.Fatalf("status: got %s (%+v), want %s", got, result.Entries[0], tt.want)
			}
			if tt.received {
				if got := string(p.read("received")); got != marker {
					t.Errorf("value that the entry received: got %q, want the value of the secret", got)
				}
			}
			for _, line := range tt.lines {
				found := false
				for _, got := range p.lines() {
					found = found || got == line
				}
				if !found {
					t.Errorf("lines: got %q from a shell that ended with the signal %d and the status %d, want the line %q among them", p.lines(), result.Entries[0].Signal, result.Entries[0].ExitStatus, line)
				}
			}

			// The result, under every formatting verb.
			if text := renderings(result, &result, result.Entries[0], &result.Entries[0], result.Entries); holdsMarker(text) {
				t.Errorf("result of the hook point: got a secret value in a rendering of it, want none")
			}
			// Every error that a command reports for the entry.
			failures := r.CheckSecrets([]Entry{entry})
			for _, class := range []exit.Class{exit.Failed, exit.Partial, exit.LiveWithFailures} {
				if failure := result.Entries[0].Failure(class); failure != nil {
					failures = append(failures, failure)
				}
			}
			for _, failure := range failures {
				if text := allTexts(failure) + renderings(failure, *failure, failure.Error()); holdsMarker(text) {
					t.Errorf("error %s: got a secret value in it, want none", failure.Code)
				}
			}
			// Every event.
			for _, event := range p.emitted() {
				if holdsMarker(renderings(event)) {
					t.Errorf("event %T: got a secret value in it, want none: the filter stands before the output", event)
				}
			}
			// The file that the entry wrote from the error message of the
			// command.
			if p.exists("message") && holdsMarker(string(p.read("message"))) {
				t.Errorf("STARSHIFT_ERROR_MESSAGE: got a secret value in it, want the redacted message")
			}
		})
	}
}

// Without the filter the output of an entry is handed on as the entry
// wrote it: the caller places the filter. The test shows that the marker
// test finds a value that is not filtered.
//
// Spec: HKS-023
func TestRun_WithoutTheFilterTheOutputIsUnchanged(t *testing.T) {
	p := newProject(t)
	p.resolved("chat_webhook", []byte(marker))
	entry := local("notify", `echo "posting to $chat_webhook"`)
	entry.Secrets = []string{"chat_webhook"}
	result := runOne(t, p, entry)
	wantStatus(t, result, StatusSucceeded)
	found := false
	for _, event := range p.emitted() {
		if written, ok := event.(output.HookOutput); ok && holdsMarker(written.Line) {
			found = true
		}
	}
	if !found {
		t.Errorf("events without the filter: got no line with the value, want the output as the entry wrote it")
	}
	// The result holds no value, with and without the filter.
	if holdsMarker(renderings(result, &result)) {
		t.Errorf("result: got a secret value in a rendering of it, want none")
	}
}
