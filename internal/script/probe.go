package script

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// RootCommand is the remote command that starts the shell of a fixed
// script as root on a server: the words of RootShell, joined by single
// spaces. Only "server setup --apply" uses it, for the setup script and
// for the probe that learns whether the account may use it
// (docs/spec/02-servers-and-ssh.md, HST-036, HST-048). sudo asks for no
// password with -n: where one is needed it fails, and nothing runs.
const RootCommand = "sudo -n bash --noprofile --norc -s"

// RootShell returns the command line of RootCommand: the shell of Shell
// under sudo, which never asks.
func RootShell() []string {
	return append([]string{"sudo", "-n"}, Shell()...)
}

// The reasons for which RootCommand did not start the shell as root, as
// RootRefusal reads them from the answer of the probe.
const (
	// RootNotInstalled: the login shell of the account found no sudo.
	RootNotInstalled = "not-installed"
	// RootPasswordNeeded: sudo ran and needs a password for the account,
	// which it never asks for with -n. sudo gives this answer to an
	// account that no rule names as well, and to one whose rule names
	// another command: it tells them apart only once it has a password
	// (docs/design/assumptions.md, F-967).
	RootPasswordNeeded = "password-needed"
	// RootNotPermitted: no rule of sudo names the account. Only the
	// implementation of sudo in Rust, which Ubuntu 26.04 offers, states
	// this apart from a password that is needed (F-969).
	RootNotPermitted = "not-permitted"
	// RootOther: the session ended in another way. The error of the probe
	// shows what it printed.
	RootOther = "other"
)

// rootNotFound is the status with which a shell ends when it does not
// find the program of its command line (F-968).
const rootNotFound = 127

// The beginnings of the lines with which sudo states, under -n, why it
// runs nothing: that it would have to ask for a password, by sudo and by
// its implementation in Rust, and that no rule names the account, by that
// implementation (F-967, F-969).
const (
	rootPasswordLine    = "sudo: a password is required"
	rootInteractiveLine = "sudo: interactive authentication is required"
	rootSorryLine       = "sudo: I'm sorry "
)

// RootRefusal returns the reason for which the probe under RootCommand
// did not print its line, from what the session printed: one of
// RootNotInstalled, RootPasswordNeeded, RootNotPermitted and RootOther.
// Every reason means that the shell did not start as root and that
// nothing ran. The reason only words the report: a line of sudo that this
// function does not know is RootOther, and the report shows it.
func RootRefusal(e *OutputError) string {
	switch {
	case e.Status == rootNotFound:
		return RootNotInstalled
	case e.Status == 0 || e.Stdout != "":
		return RootOther
	case strings.HasPrefix(e.Stderr, rootPasswordLine), strings.HasPrefix(e.Stderr, rootInteractiveLine):
		return RootPasswordNeeded
	case strings.HasPrefix(e.Stderr, rootSorryLine):
		return RootNotPermitted
	}
	return RootOther
}

// probeText prints one line that names the effective user of the session
// and then waits for the end of its input. It takes no value, reads no
// file and changes nothing. It starts no program.
//
// A caller that closes the input at once learns what a session without a
// terminal prints: anything beside the line is output of the server's
// own, such as the text of a start-up file of the login shell. A caller
// that keeps the input open holds the session open, which is how the
// sessions that a server permits on one connection are counted.
//
// The result line:
//
//	probe NUMBER   0   the session is open; NUMBER is its effective user
const probeText = prelude + `
main() {
	local line
	printf 'starshift probe %s\n' "$EUID"
	while IFS= read -r line; do
		:
	done
	exit 0
}
` + epilogue

// SessionProbe returns the script that states that its session is open.
func SessionProbe() Script { return Script{name: "session-probe", text: probeText} }

// maxShown is the number of bytes of unexpected output that an error
// shows.
const maxShown = 200

// OutputError reports that a session printed something beside the one
// line of the probe: output of the server's own on standard output or on
// standard error, or no line at all.
type OutputError struct {
	// Status is the exit status of the remote command.
	Status int
	// Stdout and Stderr hold the first bytes of what the session printed,
	// with every byte that is no printable ASCII character replaced.
	Stdout string
	Stderr string
}

// Error states what the session printed.
func (e *OutputError) Error() string {
	var parts []string
	if e.Stdout != "" {
		parts = append(parts, "standard output began with "+strconv.Quote(e.Stdout))
	}
	if e.Stderr != "" {
		parts = append(parts, "standard error began with "+strconv.Quote(e.Stderr))
	}
	if len(parts) == 0 {
		parts = append(parts, "it printed nothing")
	}
	return "the session ended with the status " + strconv.Itoa(e.Status) + " and did not print the one line of the probe: " + strings.Join(parts, "; ")
}

// shown returns the first bytes of an output of a server with every byte
// that is no printable ASCII character replaced by a question mark.
func shown(output []byte) string {
	if len(output) > maxShown {
		output = output[:maxShown]
	}
	clean := make([]byte, len(output))
	for i, c := range output {
		if c < ' ' || c > '~' {
			c = '?'
		}
		clean[i] = c
	}
	return string(clean)
}

// ParseProbe returns the effective user that the line of the probe
// names. line is the line with its line feed. It reports false for
// another text.
func ParseProbe(line string) (euid int, ok bool) {
	number, found := strings.CutPrefix(line, "starshift probe ")
	number, ended := strings.CutSuffix(number, "\n")
	if !found || !ended || number == "" || len(number) > 10 {
		return 0, false
	}
	for i := range len(number) {
		if number[i] < '0' || number[i] > '9' {
			return 0, false
		}
	}
	euid, err := strconv.Atoi(number)
	return euid, err == nil
}

// Probe runs the probe to its end on the server of the runner and
// returns the effective user of its session. The session printed nothing
// but the line of the probe.
//
// An *OutputError means that the session ran and printed something else
// or nothing: the server writes output of its own into a session, or the
// command line of the runner did not start the shell, as sudo does not
// where it would need a password. Every other error means that the script
// did not run to its end.
func Probe(ctx context.Context, runner Runner) (int, error) {
	s := SessionProbe()
	ctx, cancel := context.WithTimeout(ctx, Deadline)
	defer cancel()
	out, err := runner.Run(ctx, s, nil)
	if err != nil {
		return 0, fmt.Errorf("fixed script %s: %w", s.name, err)
	}
	euid, ok := ParseProbe(string(out.Stdout))
	if !ok || out.Status != statusDone || len(out.Stderr) != 0 {
		return 0, &OutputError{Status: out.Status, Stdout: shown(out.Stdout), Stderr: shown(out.Stderr)}
	}
	return euid, nil
}
