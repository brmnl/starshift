package output

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// sampleConfirmation returns the confirmation of a removal.
func sampleConfirmation() Confirmation {
	return Confirmation{
		Impact: []string{
			"remove: project shop, environment production, servers web-1, web-2",
			"  removed: the containers of web and worker",
			"  kept: every volume",
		},
		Question: "Remove these services?",
	}
}

const sampleImpact = "remove: project shop, environment production, servers web-1, web-2\n" +
	"  removed: the containers of web and worker\n" +
	"  kept: every volume\n"

// unreadable is a standard input that must not be read.
type unreadable struct {
	t *testing.T
}

func (u unreadable) Read([]byte) (int, error) {
	u.t.Helper()
	u.t.Errorf("standard input: got a read, want none: no answer is taken from it")
	return 0, io.EOF
}

// refusal returns the structured error of a refused confirmation.
func refusal(t *testing.T, err error) *exit.StructuredError {
	t.Helper()
	var structured *exit.StructuredError
	if !errors.As(err, &structured) {
		t.Fatalf("error: got %v, want a structured error", err)
	}
	if structured.Class != exit.Refused {
		t.Errorf("class of the error: got %d, want 4", structured.Class)
	}
	if structured.Cause == "" || structured.Observed != "nothing was changed" || len(structured.Next) == 0 {
		t.Errorf("error: got the cause %q, the observed state %q and %d next actions, want all three, and that nothing was changed",
			structured.Cause, structured.Observed, len(structured.Next))
	}
	return structured
}

// On a terminal the impact is printed, the question is asked on standard
// error and the answer is read from standard input: "y" or "yes" in any
// letter case confirms, and any other answer, an empty answer and the end
// of the input decline.
//
// Spec: CLI-014, CLI-016, OPR-027
func TestAsk_Interactive(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		typed  string
		want   Answer
		prompt string
		// ended states that the input ended inside the line of the
		// question, so that the line is ended for the person.
		ended bool
	}{
		{name: "y", input: "y\n", want: AnswerYes},
		{name: "yes_in_upper_case", input: "YES\n", want: AnswerYes},
		{name: "yes_in_mixed_case_with_spaces", input: "  Yes \r\n", want: AnswerYes},
		{name: "yes_before_the_end_of_the_input", input: "y", want: AnswerYes, ended: true},
		{name: "return_key_alone", input: "\n", want: AnswerNo},
		{name: "end_of_the_input", input: "", want: AnswerNo, ended: true},
		{name: "n", input: "n\n", want: AnswerNo},
		{name: "no", input: "no\n", want: AnswerNo},
		{name: "another_word", input: "sure\n", want: AnswerNo},
		{name: "y_twice", input: "yy\n", want: AnswerNo},
		{name: "a_line_longer_than_an_answer", input: strings.Repeat("y", 5000) + "\n", want: AnswerNo},
		{name: "typed_text", input: "shop-production-data\n", typed: "shop-production-data", want: AnswerYes},
		{name: "typed_text_in_another_case", input: "Shop-Production-Data\n", typed: "shop-production-data", want: AnswerNo},
		{name: "yes_where_a_text_must_be_typed", input: "yes\n", typed: "shop-production-data", want: AnswerNo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			c := sampleConfirmation()
			c.Typed = tt.typed
			answer, err := Ask(c, true, strings.NewReader(tt.input), &stderr)
			if answer != tt.want {
				t.Errorf("answer: got %q, want %q", answer, tt.want)
			}
			wantOutput := sampleImpact + "Remove these services? [y/N] "
			if tt.typed != "" {
				wantOutput = sampleImpact + "Remove these services? Type \"shop-production-data\" to confirm: "
			}
			if tt.ended {
				wantOutput += "\n"
			}
			if got := stderr.String(); got != wantOutput {
				t.Errorf("standard error: got %q, want the impact and the question %q", got, wantOutput)
			}
			if answer.Confirms() {
				if err != nil {
					t.Errorf("error: got %v, want none", err)
				}
				return
			}
			if code := refusal(t, err).Code; code != exit.ConfirmationDeclined {
				t.Errorf("code of the error: got %q, want %q", code, exit.ConfirmationDeclined)
			}
		})
	}
}

// With the option that answers in advance, the impact is printed and no
// question is asked, with or without a terminal, and nothing is read.
//
// Spec: CLI-014, CLI-013
func TestAsk_Preset(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		var stderr bytes.Buffer
		c := sampleConfirmation()
		c.Preset = true
		answer, err := Ask(c, interactive, unreadable{t}, &stderr)
		if answer != AnswerPreset || err != nil {
			t.Errorf("interactive %t: got the answer %q and the error %v, want %q and none", interactive, answer, err, AnswerPreset)
		}
		if got := stderr.String(); got != sampleImpact {
			t.Errorf("interactive %t: got %q on standard error, want the impact and no question", interactive, got)
		}
	}
}

// Without a terminal no question is asked and nothing is read from
// standard input, whatever it holds: the impact is printed, nothing is
// changed, and the error names the option that answers the question.
//
// Spec: CLI-013, CLI-014, OPR-027
func TestAsk_NotInteractive(t *testing.T) {
	tests := []struct {
		name   string
		option string
		want   string
	}{
		{name: "default_option", want: "--yes"},
		{name: "option_of_the_command", option: "--update-stateful", want: "--update-stateful"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			c := sampleConfirmation()
			c.Option = tt.option
			answer, err := Ask(c, false, unreadable{t}, &stderr)
			if answer != AnswerAbsent || answer.Confirms() {
				t.Errorf("answer: got %q, want %q, which does not confirm", answer, AnswerAbsent)
			}
			if got := stderr.String(); got != sampleImpact {
				t.Errorf("standard error: got %q, want the impact and no question", got)
			}
			structured := refusal(t, err)
			if structured.Code != exit.ConfirmationRequired {
				t.Errorf("code of the error: got %q, want %q", structured.Code, exit.ConfirmationRequired)
			}
			if !strings.Contains(structured.Next[0].Action, tt.want) || !strings.Contains(structured.Cause, tt.want) {
				t.Errorf("error: got the cause %q and the next action %q, want both to name %s", structured.Cause, structured.Next[0].Action, tt.want)
			}
		})
	}

	// A pipe with the answer "y" is not read as the answer.
	t.Run("piped_yes", func(t *testing.T) {
		stdin := strings.NewReader("y\ny\ny\n")
		answer, err := Ask(sampleConfirmation(), false, stdin, &bytes.Buffer{})
		if answer != AnswerAbsent || err == nil {
			t.Errorf("got the answer %q and the error %v, want %q and an error", answer, err, AnswerAbsent)
		}
		if stdin.Len() != 6 {
			t.Errorf("standard input: got %d bytes left, want all 6: nothing is read", stdin.Len())
		}
	})
}

// The answer is one line: nothing behind it is taken from standard
// input.
//
// Spec: CLI-014
func TestAsk_ReadsOneLine(t *testing.T) {
	stdin := strings.NewReader("yes\nthe next line\n")
	answer, err := Ask(sampleConfirmation(), true, stdin, &bytes.Buffer{})
	if answer != AnswerYes || err != nil {
		t.Fatalf("got the answer %q and the error %v, want %q and none", answer, err, AnswerYes)
	}
	rest, err := io.ReadAll(stdin)
	if err != nil || string(rest) != "the next line\n" {
		t.Errorf("rest of standard input: got %q and the error %v, want the next line", rest, err)
	}
}

// A question that cannot be written is not asked, and an answer that
// cannot be read declines. With the option that answers in advance, a
// failed write does not stop the command.
//
// Spec: CLI-013, CLI-014
func TestAsk_StreamFailures(t *testing.T) {
	broken := errors.New("the terminal is gone")
	t.Run("question_cannot_be_written", func(t *testing.T) {
		answer, err := Ask(sampleConfirmation(), true, unreadable{t}, failingWriter{broken})
		if answer != AnswerAbsent {
			t.Errorf("answer: got %q, want %q", answer, AnswerAbsent)
		}
		if structured := refusal(t, err); structured.Code != exit.ConfirmationRequired || !strings.Contains(structured.Cause, broken.Error()) {
			t.Errorf("error: got the code %q and the cause %q, want %q and the failure of the write", structured.Code, structured.Cause, exit.ConfirmationRequired)
		}
	})
	t.Run("answer_cannot_be_read", func(t *testing.T) {
		answer, err := Ask(sampleConfirmation(), true, io.MultiReader(strings.NewReader("ye"), failingReader{broken}), &bytes.Buffer{})
		if answer != AnswerNo {
			t.Errorf("answer: got %q, want %q", answer, AnswerNo)
		}
		if structured := refusal(t, err); structured.Code != exit.ConfirmationDeclined || !strings.Contains(structured.Cause, broken.Error()) {
			t.Errorf("error: got the code %q and the cause %q, want %q and the failure of the read", structured.Code, structured.Cause, exit.ConfirmationDeclined)
		}
	})
	t.Run("answered_in_advance", func(t *testing.T) {
		c := sampleConfirmation()
		c.Preset = true
		answer, err := Ask(c, false, unreadable{t}, failingWriter{broken})
		if !answer.Confirms() || !errors.Is(err, broken) {
			t.Errorf("got the answer %q and the error %v, want a confirming answer and the failure of the write", answer, err)
		}
		var structured *exit.StructuredError
		if errors.As(err, &structured) {
			t.Errorf("error: got a structured error %v, want none: the command proceeds", err)
		}
	})
}

// failingReader is a standard input that cannot be read.
type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// Text of the impact that comes from a server writes no control
// sequence.
//
// Spec: CLI-014
func TestAsk_ImpactIsShownSafely(t *testing.T) {
	var stderr bytes.Buffer
	c := Confirmation{Impact: []string{"removed: the container \x1b[2Jweb"}, Question: "Remove?", Preset: true}
	if _, err := Ask(c, false, unreadable{t}, &stderr); err != nil {
		t.Fatalf("Ask: got error %v, want none", err)
	}
	if want := "removed: the container \\x1b[2Jweb\n"; stderr.String() != want {
		t.Errorf("standard error: got %q, want %q", stderr.String(), want)
	}
}

// A run asks through its streams and records each confirmation with its
// answer in the operation log. While the question is open, live progress
// is not redrawn; it is drawn again afterwards.
//
// Spec: CLI-014, CLI-025
func TestRun_Confirm(t *testing.T) {
	tests := []struct {
		name        string
		interactive bool
		preset      bool
		input       string
		want        Answer
		code        exit.Code
	}{
		{name: "yes", interactive: true, input: "y\n", want: AnswerYes},
		{name: "no", interactive: true, input: "\n", want: AnswerNo, code: exit.ConfirmationDeclined},
		{name: "preset", preset: true, want: AnswerPreset},
		{name: "absent", want: AnswerAbsent, code: exit.ConfirmationRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr, log bytes.Buffer
			clock := sampleStart()
			run := NewRun(RunSetup{
				Header:   sampleHeader(),
				Settings: Settings{Progress: LiveProgress, Interactive: tt.interactive},
				Stderr:   &stderr,
				Logs:     []LogSink{{Name: "log", Writer: &log}},
				Now:      func() time.Time { return clock },
				Width:    func() int { return wideTerminal },
			})
			run.Emit(PhaseStarted{Phase: PhasePreflight})
			c := sampleConfirmation()
			c.Preset = tt.preset
			answer, err := run.Confirm(t.Context(), c, strings.NewReader(tt.input))
			if answer != tt.want {
				t.Errorf("answer: got %q, want %q", answer, tt.want)
			}
			if tt.code == "" {
				if err != nil {
					t.Errorf("error: got %v, want none", err)
				}
			} else if structured := refusal(t, err); structured.Code != tt.code {
				t.Errorf("code of the error: got %q, want %q", structured.Code, tt.code)
			}

			question := ""
			if tt.interactive {
				question = "Remove these services? [y/N] "
			}
			// The line that changes is erased before the impact, and
			// drawn again after the answer.
			want := "preflight  running  0s\n" + "\x1b[1A\r\x1b[J" + sampleImpact + question + "preflight  running  0s\n"
			if got := stderr.String(); got != want {
				t.Errorf("standard error:\n got %q\nwant %q", got, want)
			}
			events := decodeLog(t, log.String())
			last := events[len(events)-1]
			if last.Type != logConfirmation || last.data(t)["question"] != "Remove these services?" || last.data(t)["answer"] != string(tt.want) {
				t.Errorf("last event of the operation log: got %s with the data %s, want the confirmation with the answer %q", last.Type, last.Data, tt.want)
			}
		})
	}

	t.Run("the_impact_cannot_be_written_and_the_answer_was_given_in_advance", func(t *testing.T) {
		broken := errors.New("the terminal is gone")
		run := NewRun(RunSetup{Header: sampleHeader(), Settings: Settings{Progress: PlainLines}, Stderr: failingWriter{broken}, Now: sampleStart})
		c := sampleConfirmation()
		c.Preset = true
		if answer, err := run.Confirm(t.Context(), c, unreadable{t}); answer != AnswerPreset || err != nil {
			t.Errorf("Confirm: got the answer %q and the error %v, want %q and none: the command proceeds", answer, err, AnswerPreset)
		}
		if _, err := run.Finish(Final{Class: exit.Success}); !errors.Is(err, broken) {
			t.Errorf("Finish: got error %v, want the failure of the write", err)
		}
	})
}
