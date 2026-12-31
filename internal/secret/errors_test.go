package secret

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Every code of the table of SCT-014 that a resolution reports gives an
// error with that code and the exit class 4.
//
// Spec: SCT-014
func TestWithCode(t *testing.T) {
	reported := 0
	for _, declared := range exit.Codes() {
		// secret.not_deliverable is the code of a consumer of a value
		// (SCT-016): the package that delivers a secret reports it, and
		// no read of a source does. secret.not_given is the code of the
		// check of a release record (SCT-026), which is made before any
		// secret is resolved.
		if !strings.HasPrefix(string(declared.Code), "secret.") || declared.Code == exit.SecretNotDeliverable || declared.Code == exit.SecretNotGiven {
			continue
		}
		reported++
		t.Run(string(declared.Code), func(t *testing.T) {
			got := withCode(declared.Code)
			if got.Code != declared.Code || got.Class != exit.Refused {
				t.Errorf("withCode(%s): got the code %s and the class %d, want the code and the class %d", declared.Code, got.Code, got.Class, exit.Refused)
			}
			if !slices.Equal(declared.Classes, []exit.Class{exit.Refused}) {
				t.Errorf("declared classes of %s: got %v, want the class %d only", declared.Code, declared.Classes, exit.Refused)
			}
		})
	}
	if reported != 10 {
		t.Errorf("declared codes of secrets: got %d, want the 10 codes that a resolution reports", reported)
	}
	t.Run("other_code", func(t *testing.T) {
		got := withCode(exit.ConfigInvalid)
		if got.Code != exit.InternalUnexpected || got.Class != exit.Failed {
			t.Errorf("withCode of another code: got %s with the class %d, want %s with the class %d", got.Code, got.Class, exit.InternalUnexpected, exit.Failed)
		}
	})
}

// Spec: SCT-014
func TestFault_Failure(t *testing.T) {
	tests := []struct {
		name    string
		fault   fault
		secrets []string
		message string
		next    []exit.Action
	}{
		{
			name:    "one_secret",
			fault:   fault{code: exit.SecretSourceMissing, reason: "the environment variable MYAPP_API_KEY is not set", cause: "why", next: []exit.Action{{Action: "set it"}}},
			secrets: []string{"api_key"},
			message: "the secret api_key could not be resolved: the environment variable MYAPP_API_KEY is not set",
			next:    []exit.Action{{Action: "set it"}},
		},
		{
			name:    "two_secrets",
			fault:   fault{code: exit.SecretSourceMissing, reason: "the file keys.json does not exist", cause: "why", next: []exit.Action{{Action: "create it"}}},
			secrets: []string{"db_user", "db_password"},
			message: "the secrets db_user and db_password could not be resolved: the file keys.json does not exist",
			next:    []exit.Action{{Action: "create it"}},
		},
		{
			name:    "three_secrets_of_a_command",
			fault:   fault{code: exit.SecretCommandFailed, reason: "the command store get ended with the exit status 1", cause: "why", next: []exit.Action{{Action: "correct it"}}, command: true},
			secrets: []string{"a", "b", "c"},
			message: "the secrets a, b and c could not be resolved: the command store get ended with the exit status 1",
			next: []exit.Action{
				{Action: "correct it"},
				{Action: "see the error output of the command, on a terminal only", Command: "starshift secrets check --show-command-output a b c"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.fault.failure(tt.secrets)
			if got.Message != tt.message {
				t.Errorf("message: got %q, want %q", got.Message, tt.message)
			}
			if !slices.Equal(got.Next, tt.next) {
				t.Errorf("next actions: got %+v, want %+v", got.Next, tt.next)
			}
			if got.Code != tt.fault.code || got.Class != exit.Refused || got.Cause != "why" || got.Observed != notRead {
				t.Errorf("error: got %+v, want the code and the cause of the fault, the class %d and the observed state", *got, exit.Refused)
			}
			if len(tt.fault.next) != 1 {
				t.Errorf("next actions of the fault after failure: got %d, want them unchanged", len(tt.fault.next))
			}
		})
	}
}

func TestUndefinedError(t *testing.T) {
	var err error = &UndefinedError{Name: "db_password"}
	var undefined *UndefinedError
	if !errors.As(err, &undefined) || undefined.Name != "db_password" {
		t.Fatalf("errors.As: got %v, want the *UndefinedError", undefined)
	}
	if want := "the secret db_password is not defined in the configuration"; err.Error() != want {
		t.Errorf("Error: got %q, want %q", err.Error(), want)
	}
	if exit.ClassOf(err) != exit.Failed {
		t.Errorf("class of an *UndefinedError: got %d, want %d, because the caller gives the error of the command", exit.ClassOf(err), exit.Failed)
	}
}
