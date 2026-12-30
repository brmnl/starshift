package output

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// defaultPreset is the option that answers a confirmation in advance.
const defaultPreset = "--yes"

// maxAnswer limits the bytes that are read as an answer.
const maxAnswer = 1024

// Confirmation is a confirmation that a command needs before it changes
// anything.
type Confirmation struct {
	// Impact holds the lines that state the impact: the project, the
	// environment, the servers, what will be removed, stopped,
	// interrupted or deleted, and what is kept. It is printed in every
	// case.
	Impact []string
	// Question is the question, such as "Remove these services?".
	Question string
	// Typed is the text that the person must type where the owning
	// document demands one. Left empty, "y" or "yes" confirms, in any
	// letter case.
	Typed string
	// Preset states that the option that answers the question in advance
	// was typed on the command line.
	Preset bool
	// Option is that option. Left empty, it is --yes.
	Option string
}

// Confirms reports whether a command proceeds after the answer.
func (a Answer) Confirms() bool {
	return a == AnswerYes || a == AnswerPreset
}

// Ask prints the impact of a confirmation to standard error and obtains
// the answer.
//
//   - With the option that answers in advance, no question is asked: the
//     answer is AnswerPreset.
//   - When the invocation is not interactive, no question is asked and
//     nothing is read from standard input, whatever it is: the answer is
//     AnswerAbsent, and the error has the code confirmation.required and
//     names the option.
//   - Otherwise the question is written to standard error and one line is
//     read from standard input. Any answer other than the confirming one,
//     an empty answer and the end of the input decline: the answer is
//     AnswerNo, and the error has the code confirmation.declined.
//
// The command proceeds exactly when the answer confirms. With such an
// answer, an error states only that standard error could not be written.
// Every other error is a structured error with exit class 4.
func Ask(c Confirmation, interactive bool, stdin io.Reader, stderr io.Writer) (Answer, error) {
	return AskContext(context.Background(), c, interactive, stdin, stderr)
}

// AskContext obtains the answer as Ask does, and ends a question that
// waits for its answer when ctx ends, as it does after a signal: it then
// writes a line feed to standard error, so that what follows starts on a
// line of its own, and returns AnswerAbsent with an error that wraps the
// cause of ctx. Nothing was confirmed then.
//
// A read of standard input cannot be ended. The read of a question that
// ctx ended stays behind until the input gives a line or ends, and what
// it reads is dropped.
func AskContext(ctx context.Context, c Confirmation, interactive bool, stdin io.Reader, stderr io.Writer) (Answer, error) {
	option := c.Option
	if option == "" {
		option = defaultPreset
	}
	var impact strings.Builder
	for _, text := range c.Impact {
		impact.WriteString(visible(text) + "\n")
	}
	_, writeErr := io.WriteString(stderr, impact.String())
	if writeErr != nil {
		writeErr = fmt.Errorf("write the impact to standard error: %w", writeErr)
	}
	if c.Preset {
		return AnswerPreset, writeErr
	}
	if !interactive {
		return AnswerAbsent, confirmationRequired(option,
			"standard input and standard error are not both terminals, and "+option+" was not given")
	}
	if writeErr == nil {
		if _, err := io.WriteString(stderr, prompt(c)); err != nil {
			writeErr = fmt.Errorf("write the question to standard error: %w", err)
		}
	}
	if writeErr != nil {
		// A question that the person cannot see is not asked.
		return AnswerAbsent, confirmationRequired(option, writeErr.Error())
	}

	// The answer is read by a goroutine of its own, which touches nothing
	// but the input: when ctx ends first, nobody waits for it.
	type line struct {
		text     string
		complete bool
		err      error
	}
	read := make(chan line, 1)
	go func() {
		text, complete, err := readAnswer(stdin)
		read <- line{text: text, complete: complete, err: err}
	}()
	var text string
	var complete bool
	var readErr error
	select {
	case got := <-read:
		text, complete, readErr = got.text, got.complete, got.err
	case <-ctx.Done():
		// The question stays without an answer on its line. The error of
		// this write adds nothing to the end of the question.
		_, _ = io.WriteString(stderr, "\n")
		return AnswerAbsent, fmt.Errorf("the question was ended before it was answered: %w", context.Cause(ctx))
	}
	if !complete {
		// The input ended inside the line of the question. The error of
		// this write adds nothing to the answer.
		_, _ = io.WriteString(stderr, "\n")
	}
	answer := strings.TrimSpace(text)
	confirmed := strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
	if c.Typed != "" {
		confirmed = answer == c.Typed
	}
	if confirmed {
		return AnswerYes, nil
	}
	cause := "the answer was not the confirming one"
	switch {
	case readErr != nil:
		cause = "the answer could not be read from standard input: " + readErr.Error()
	case answer == "" && !complete:
		cause = "the input ended before an answer was given"
	case answer == "":
		cause = "the answer was empty"
	}
	return AnswerNo, &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ConfirmationDeclined,
		Message:  "the confirmation was declined",
		Cause:    cause,
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "run the command again and confirm, or give " + option + " after reading the impact"}},
	}
}

// prompt returns the text that asks.
func prompt(c Confirmation) string {
	if c.Typed != "" {
		return visible(c.Question) + " Type " + strconv.Quote(c.Typed) + " to confirm: "
	}
	return visible(c.Question) + " [y/N] "
}

// readAnswer reads one line from standard input, byte by byte, so that
// nothing behind the line is consumed. complete states that the line
// ended with a line feed. A line longer than the limit is no answer.
func readAnswer(stdin io.Reader) (text string, complete bool, err error) {
	var answer []byte
	one := make([]byte, 1)
	for {
		n, readErr := stdin.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				return string(answer), true, nil
			}
			if len(answer) == maxAnswer {
				return "", true, nil
			}
			answer = append(answer, one[0])
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return string(answer), false, nil
			}
			return "", false, readErr
		}
	}
}

// confirmationRequired returns the error of a confirmation that could
// not be asked for.
func confirmationRequired(option, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ConfirmationRequired,
		Message:  "the command needs a confirmation, and no question can be asked",
		Cause:    cause,
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "read the impact, then run the command again with " + option}},
	}
}
