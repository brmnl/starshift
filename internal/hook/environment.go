package hook

import (
	"bytes"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/subprocess"
)

// maxVariable is the largest value of a secret that an entry receives as
// an environment variable: 64 KiB (SCT-016).
const maxVariable = 64 << 10

// environment returns the complete environment of an entry that starts
// at the time now: the variables of the four rows of HKS-006 and no
// others. Where two rows supply the same name, the later row wins.
//
//  1. The variables that every declared command takes over from the
//     starshift process, each if it is set.
//  2. The variables that pass_environment selects, each if it is set.
//  3. The secrets of the list of the entry, each under its name
//     (HKS-008).
//  4. The variables of HKS-007.
//
// Nothing else of the starshift process is inherited. A variable that a
// defined secret names as its source is left out of the first two rows,
// and so is every variable of the starshift process whose name begins
// with STARSHIFT_: an entry receives the value of a secret only as a
// secret of its list.
//
// The second result states why the entry does not run, and is empty for
// an entry that runs: a secret of its list has no value, or its value
// cannot be an environment variable. The statement holds no value.
func (r *Runner) environment(point Point, entry Entry, variables Variables, now time.Time) ([]string, string) {
	environment := subprocess.NewEnvironment(subprocess.Parent{
		Lookup:   r.options.Lookup,
		Environ:  r.options.Environ,
		Withheld: func(name string) bool { return r.sources[name] },
	})
	environment.Inherit()
	environment.Pass(entry.PassEnvironment)
	for _, name := range entry.Secrets {
		if !subprocess.IsName(name) {
			return nil, "the name of the secret " + name + " cannot be the name of an environment variable"
		}
		value, resolved := r.valueOf(name)
		if !resolved || value.IsZero() {
			return nil, "the secret " + name + " of the entry has no value: it is not resolved"
		}
		if why := undeliverable(value); why != "" {
			return nil, "the secret " + name + " cannot be an environment variable of the entry: " + why
		}
		// The one place at which a secret leaves its type: the
		// environment of the entry that names it.
		environment.Set(name, string(value.Reveal()))
	}
	for _, one := range variables.of(point, entry, now, r.redact) {
		environment.Set(one.name, one.value)
	}
	return environment.Entries(), ""
}

// valueOf returns the value of a resolved secret through the function of
// the caller.
func (r *Runner) valueOf(name string) (secret.Value, bool) {
	if r.options.Secret == nil {
		return secret.Value{}, false
	}
	return r.options.Secret(name)
}

// undeliverable states why a secret cannot be the environment variable
// of an entry, and returns an empty text for one that can (SCT-016). The
// statement holds nothing of the value.
func undeliverable(value secret.Value) string {
	content := value.Reveal()
	defer clear(content)
	switch {
	case len(content) > maxVariable:
		return "its value is larger than 64 KiB"
	case bytes.IndexByte(content, 0) >= 0:
		return "its value holds a NUL byte"
	case !utf8.Valid(content):
		return "its value is no valid UTF-8"
	}
	return ""
}

// CheckSecrets returns an error for each secret of the lists of the
// entries whose value cannot be the environment variable of an entry
// (HKS-008, SCT-016): secret.not_deliverable, with the exit class 4. One
// error covers a secret, in the order in which the entries name the
// secrets, and names the entries that receive it. A command calls it
// when it has resolved the secrets of the entries, before the first
// action that depends on them (SCT-013).
//
// A secret that has no value is left out: its resolution failed or did
// not take place, which the resolver reports. An entry never runs with a
// secret that this check refuses, whether or not the check was called.
func (r *Runner) CheckSecrets(entries []Entry) []*exit.StructuredError {
	var failures []*exit.StructuredError
	reported := map[string]bool{}
	for _, entry := range entries {
		for _, name := range entry.Secrets {
			if reported[name] {
				continue
			}
			value, resolved := r.valueOf(name)
			if !resolved {
				continue
			}
			why := undeliverable(value)
			if why == "" {
				continue
			}
			reported[name] = true
			var receivers []string
			for _, other := range entries {
				for _, named := range other.Secrets {
					if named == name {
						receivers = append(receivers, other.ID)
						break
					}
				}
			}
			subject := "the hook entry " + receivers[0]
			if len(receivers) > 1 {
				subject = "the hook entries " + strings.Join(receivers[:len(receivers)-1], ", ") + " and " + receivers[len(receivers)-1]
			}
			failures = append(failures, &exit.StructuredError{
				Class:    exit.Refused,
				Code:     exit.SecretNotDeliverable,
				Message:  "the secret " + name + " cannot be delivered to " + subject + " as an environment variable: " + why,
				Cause:    "an entry receives a secret as an environment variable, whose value is valid UTF-8, holds no NUL byte and has at most 64 KiB",
				Observed: "no entry that receives the secret ran",
				Next: []exit.Action{{
					Action: "give the secret a value that can be an environment variable, or let the entry read the value from its source itself",
				}},
			})
		}
	}
	return failures
}
