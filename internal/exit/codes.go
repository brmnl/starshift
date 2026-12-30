package exit

// Code is an error code: the stable identifier of one condition, in the
// form <area>.<condition>. A code never changes its meaning and never
// moves to another exit class.
type Code string

// The error codes of starshift. Every error is created with one of these
// constants, and Codes describes each of them: a test fails for a constant
// without a description and for an error that is created with another
// value. A package that reports a new condition adds its code here.
const (
	ConfigInvalid                   Code = "config.invalid"
	InternalUnexpected              Code = "internal.unexpected"
	RuntimeDirectory                Code = "runtime.directory"
	SSHClientMissing                Code = "ssh.client_missing"
	SSHClientUnsupported            Code = "ssh.client_unsupported"
	SSHSharedAddress                Code = "ssh.shared_address"
	StateUnsupportedFormat          Code = "state.unsupported_format"
	UsageConflictingOptions         Code = "usage.conflicting_options"
	UsageInvalidEnvironmentVariable Code = "usage.invalid_environment_variable"
	UsageInvalidValue               Code = "usage.invalid_value"
	UsageOptionNotApplicable        Code = "usage.option_not_applicable"
	UsageUnknownCommand             Code = "usage.unknown_command"
	UsageUnknownOption              Code = "usage.unknown_option"
)

// CodeDeclaration states what the published list of error codes says about
// one code.
type CodeDeclaration struct {
	Code Code
	// Classes holds the exit classes that an error with the code can lead
	// to on its own, in ascending order. Most codes have one class.
	Classes []Class
	// Meaning states the condition that the code identifies.
	Meaning string
	// Next states the typical next action.
	Next string
}

// Codes returns the declaration of every error code that this version of
// starshift can report, in ascending order of the codes. The published
// list, docs/reference/error-codes.md, is written from it.
func Codes() []CodeDeclaration {
	return []CodeDeclaration{
		{
			Code:    ConfigInvalid,
			Classes: []Class{InvalidConfiguration},
			Meaning: "The configuration is not valid",
			Next:    "Correct the configuration and check it with `starshift config validate`",
		},
		{
			Code:    InternalUnexpected,
			Classes: []Class{Failed, Partial},
			Meaning: "An internal error occurred. The class is 1 when no server was changed before it",
			Next:    "Run the command again. If the error persists, report it with the output of `starshift version`",
		},
		{
			Code:    RuntimeDirectory,
			Classes: []Class{Refused},
			Meaning: "The private directory of the invocation on the operator machine could not be created or used, or the folder of `starshift` that holds it grants access to the group or to others",
			Next:    "Set the mode of the named folder to 0700, or make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to",
		},
		{
			Code:    SSHClientMissing,
			Classes: []Class{Refused},
			Meaning: "No `ssh` program was found through the absolute entries of `PATH`",
			Next:    "Install the OpenSSH client, version 8.9 or later, or add its folder to `PATH`",
		},
		{
			Code:    SSHClientUnsupported,
			Classes: []Class{Refused},
			Meaning: "The `ssh` program is not the OpenSSH client, is older than version 8.9 or reports no version",
			Next:    "Install the OpenSSH client, version 8.9 or later, and place its folder first in `PATH`",
		},
		{
			Code:    SSHSharedAddress,
			Classes: []Class{Refused},
			Meaning: "Two servers that the command contacts have the same address, so their connection settings cannot be kept apart",
			Next:    "Limit the command with `--servers` to one of the two servers",
		},
		{
			Code:    StateUnsupportedFormat,
			Classes: []Class{Refused},
			Meaning: "The state directory of a server has a format that this version of `starshift` does not support",
			Next:    "Run the command with the version of `starshift` that the message names, or a later one",
		},
		{
			Code:    UsageConflictingOptions,
			Classes: []Class{Usage},
			Meaning: "Two options contradict each other, or an option that takes one value was given more than once with different values",
			Next:    "Give one of the options, or give the option once",
		},
		{
			Code:    UsageInvalidEnvironmentVariable,
			Classes: []Class{Usage},
			Meaning: "A recognised environment variable has a value that is not valid",
			Next:    "Set the variable to a valid value, or unset it",
		},
		{
			Code:    UsageInvalidValue,
			Classes: []Class{Usage},
			Meaning: "The value of an option is missing or not valid, a switch was given a value, or the command line holds an argument that the command does not take",
			Next:    "Correct the value as the help of the command states",
		},
		{
			Code:    UsageOptionNotApplicable,
			Classes: []Class{Usage},
			Meaning: "A global option was given to a command that does not accept it",
			Next:    "Leave the option out; the help of the command lists the global options that apply",
		},
		{
			Code:    UsageUnknownCommand,
			Classes: []Class{Usage},
			Meaning: "The command line names no command, or its first word is not a command",
			Next:    "Choose a command from the overview of `starshift --help`",
		},
		{
			Code:    UsageUnknownOption,
			Classes: []Class{Usage},
			Meaning: "The command line holds an option that the command does not have, or an option of a command before the name of the command",
			Next:    "Choose an option from the help of the command",
		},
	}
}

// LookupCode returns the declaration of a code. It reports false for a
// code that is not declared.
func LookupCode(code Code) (CodeDeclaration, bool) {
	for _, declaration := range Codes() {
		if declaration.Code == code {
			return declaration, true
		}
	}
	return CodeDeclaration{}, false
}
