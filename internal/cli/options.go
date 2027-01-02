package cli

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
)

// optionKind states whether an option takes a value.
type optionKind int

const (
	// kindSwitch is an option without a value.
	kindSwitch optionKind = iota
	// kindCounter is an option without a value that can be given more than once.
	kindCounter
	// kindValue is an option that takes one value.
	kindValue
	// kindList is an option that takes a list: the values are separated by
	// commas, and every further use of the option adds to the list.
	kindList
)

// takesValue reports whether an option of the kind is followed by a value.
func (k optionKind) takesValue() bool {
	return k == kindValue || k == kindList
}

// option describes one option of the command line: how it is written, and
// what the help says about it.
type option struct {
	name    string
	short   string
	kind    optionKind
	value   string
	def     string
	meaning string
	// everywhere marks a global option that every command accepts.
	everywhere bool
	// check returns why a value is not valid, or the empty string.
	check func(value string) string
}

// form returns the option as it is typed, with its short form and value.
func (o option) form() string {
	s := "--" + o.name
	if o.short != "" {
		s += ", -" + o.short
	}
	if o.kind.takesValue() {
		s += " <" + o.value + ">"
	}
	return s
}

// Names of the global options.
const (
	optionConfig          = "config"
	optionEnvironment     = "environment"
	optionServers         = "servers"
	optionServices        = "services"
	optionOutput          = "output"
	optionVerbose         = "verbose"
	optionQuiet           = "quiet"
	optionYes             = "yes"
	optionNoColor         = "no-color"
	optionTimeout         = "timeout"
	optionConnectTimeout  = "connect-timeout"
	optionSSHProfile      = "ssh-profile"
	optionConnectParallel = "connect-parallel"
	optionLockWait        = "lock-wait"
	optionLogFile         = "log-file"
	optionHelp            = "help"
)

// Output forms.
const (
	outputText = "text"
	outputJSON = "json"
)

// SSH profiles.
const (
	profileOperator = "operator"
	profileIsolated = "isolated"
)

// Limits of the values of global options.
const (
	minConnectTimeout  = time.Second
	maxConnectTimeout  = 5 * time.Minute
	minConnectParallel = 1
	maxConnectParallel = 64
)

// globalOptions returns every global option of starshift, each with the
// rule of its value. A command accepts the ones marked for every command
// and the ones that the table of globalsByCommand names for it; the others
// are known, so that their use is reported as an option that does not
// apply.
func globalOptions() []option {
	return []option{
		{name: optionConfig, kind: kindValue, value: "file", def: "STARSHIFT_CONFIG, otherwise the file found in the current directory", meaning: "Select the configuration file"},
		{name: optionEnvironment, kind: kindValue, value: "name", def: "the only environment of the configuration, unless it is named production", meaning: "Select the environment"},
		{name: optionServers, kind: kindList, value: "selection", def: "all servers that the command targets", meaning: "Limit the command to the selected servers"},
		{name: optionServices, kind: kindList, value: "selection", def: "all services that the command targets", meaning: "Limit the command to the selected services"},
		{name: optionOutput, kind: kindValue, value: "text|json", def: "STARSHIFT_OUTPUT, otherwise text", meaning: "Select the form of the result", check: checkOutput},
		{name: optionVerbose, short: "v", kind: kindCounter, def: "off", meaning: "Show more detail; can be given twice", everywhere: true},
		{name: optionQuiet, short: "q", kind: kindSwitch, def: "off", meaning: "Show warnings and errors only", everywhere: true},
		{name: optionYes, short: "y", kind: kindSwitch, def: "off", meaning: "Answer confirmation questions with yes"},
		{name: optionNoColor, kind: kindSwitch, def: "off", meaning: "Turn colour off", everywhere: true},
		{name: optionTimeout, kind: kindValue, value: "duration", def: "none", meaning: "Limit the work of the invocation", check: checkPositiveDuration},
		{name: optionConnectTimeout, kind: kindValue, value: "duration", def: "15s", meaning: "Limit the time to establish a connection, from 1s to 5m", check: checkConnectTimeout},
		{name: optionSSHProfile, kind: kindValue, value: "operator|isolated", def: "STARSHIFT_SSH_PROFILE, otherwise operator", meaning: "Select the SSH profile", check: checkSSHProfile},
		{name: optionConnectParallel, kind: kindValue, value: "number", def: "8", meaning: "Set the number of connections established at the same time, from 1 to 64", check: checkConnectParallel},
		{name: optionLockWait, kind: kindValue, value: "duration", def: "none: a held lock refuses at once", meaning: "Try again for a held lock until the duration has passed", check: checkPositiveDuration},
		{name: optionLogFile, kind: kindValue, value: "file", def: "none", meaning: "Write the operation log of the invocation to the file"},
		{name: optionHelp, short: "h", kind: kindSwitch, def: "off", meaning: "Print help", everywhere: true},
	}
}

// globalsByCommand returns the table that states which command accepts
// which global option: for each command, the global options that it
// accepts besides the ones that every command accepts. The grammar, the
// help and the tests read this one table.
func globalsByCommand() map[string][]string {
	return map[string][]string{
		commandDeploy: {
			optionConfig, optionEnvironment, optionServers, optionServices, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandRollback: {
			optionConfig, optionEnvironment, optionServers, optionServices, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandRun: {
			optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandServiceStop: {
			optionConfig, optionEnvironment, optionServers, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandBuild:  {optionConfig, optionEnvironment, optionServices, optionOutput, optionTimeout, optionLogFile},
		commandExec:   {optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLogFile},
		commandStatus: {optionConfig, optionEnvironment, optionServers, optionServices, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandLogs:   {optionConfig, optionEnvironment, optionServers, optionServices, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandIngressLogs: {
			optionConfig, optionEnvironment, optionServers, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel,
		},
		commandRemove: {
			optionConfig, optionEnvironment, optionServers, optionServices, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandPrune: {
			optionConfig, optionEnvironment, optionServers, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandVolumeRemove: {
			optionConfig, optionEnvironment, optionServers, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandRecover: {
			optionConfig, optionEnvironment, optionServers, optionOutput, optionYes, optionTimeout,
			optionConnectTimeout, optionSSHProfile, optionConnectParallel, optionLockWait, optionLogFile,
		},
		commandReleases:       {optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandLockStatus:     {optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandServerCheck:    {optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandServerSetup:    {optionConfig, optionEnvironment, optionServers, optionOutput, optionYes, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandServerTrust:    {optionConfig, optionEnvironment, optionServers, optionOutput, optionTimeout, optionConnectTimeout, optionSSHProfile, optionConnectParallel},
		commandInit:           {optionConfig, optionOutput},
		commandConfigValidate: {optionConfig, optionEnvironment, optionOutput},
		commandConfigShow:     {optionConfig, optionEnvironment, optionServers, optionOutput},
		commandConfigRender:   {optionConfig, optionOutput},
		commandConfigSchema:   {optionOutput},
		commandDoctor:         {optionConfig, optionEnvironment, optionOutput},
		commandVersion:        {optionOutput},
		commandCompletion:     {optionOutput},
	}
}

// oneOf returns the check of a value that is one of a fixed set of words.
func oneOf(words ...string) func(value string) string {
	return func(value string) string {
		for _, word := range words {
			if value == word {
				return ""
			}
		}
		last := len(words) - 1
		if last == 1 {
			return "the value is neither " + words[0] + " nor " + words[1]
		}
		return "the value is none of " + strings.Join(words[:last], ", ") + " and " + words[last]
	}
}

func checkOutput(value string) string {
	return oneOf(outputText, outputJSON)(value)
}

func checkSSHProfile(value string) string {
	return oneOf(profileOperator, profileIsolated)(value)
}

// parseDuration reads a duration and returns why the value is not one, or
// the empty string.
func parseDuration(value string) (time.Duration, string) {
	d, err := duration.Parse(value)
	if err == nil {
		return d, ""
	}
	var syntax *duration.SyntaxError
	if errors.As(err, &syntax) {
		return 0, syntax.Reason
	}
	return 0, err.Error()
}

// checkPositiveDuration is the check of a duration that states a limit:
// zero limits nothing and is not accepted.
func checkPositiveDuration(value string) string {
	d, reason := parseDuration(value)
	if reason == "" && d <= 0 {
		return "the duration is zero; it must be greater than zero"
	}
	return reason
}

func checkConnectTimeout(value string) string {
	d, reason := parseDuration(value)
	if reason == "" && (d < minConnectTimeout || d > maxConnectTimeout) {
		return "the duration is outside the range from 1s to 5m"
	}
	return reason
}

func checkConnectParallel(value string) string {
	n, ok := wholeNumber(value)
	if !ok || n < minConnectParallel || n > maxConnectParallel {
		return fmt.Sprintf("the value is not a whole number from %d to %d", minConnectParallel, maxConnectParallel)
	}
	return ""
}

// wholeNumber reads a non-negative whole number that is written in decimal
// digits, without a sign. It reports false for any other text and for a
// number that is too large to hold.
func wholeNumber(value string) (int, bool) {
	if !isDigits(value) {
		return 0, false
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, false
	}
	return n, true
}

// isDigits reports whether the value holds decimal digits and nothing else.
func isDigits(value string) bool {
	for _, c := range []byte(value) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return value != ""
}

// line is a command line after it was read: the command it names, the
// options it gives and the arguments that remain.
type line struct {
	help    bool
	command *command
	// group is the first word when it names a command that has
	// subcommands.
	group string
	// word is the first word that names no command: the first word of the
	// command line, or the word after a command that has subcommands.
	word string
	// given holds the values of each option in the order typed, with an
	// empty value for an option that takes none.
	given     map[string][]string
	arguments []string
	// passed holds the arguments after "--", which are the last ones of
	// arguments: a command that defines such arguments passes them on
	// unchanged.
	passed []string
	// placed holds the options in the order typed, each with its place
	// among the arguments that were read.
	placed []placedOption
	// wordAt is the index of word among the arguments that were read.
	wordAt int
}

// placedOption is one use of an option on a command line.
type placedOption struct {
	name  string
	value string
	// from is the index of the argument that holds the option, and to
	// that of the first argument after it and after its value. The short
	// options of one group share their argument.
	from, to int
}

// give records one use of an option.
func (ln *line) give(name, value string, from, to int) {
	ln.given[name] = append(ln.given[name], value)
	ln.placed = append(ln.placed, placedOption{name: name, value: value, from: from, to: to})
}

// list returns the list of an option that takes one: the values of every
// use of the option, in the order typed, each separated at its commas. An
// empty value is kept, so that the check of the list can report its place.
func (ln line) list(name string) []string {
	var values []string
	for _, given := range ln.given[name] {
		values = append(values, strings.Split(given, ",")...)
	}
	return values
}

// scan reads a command line against the grammar of starshift. It returns
// the first problem in the order of the command line. A request for help is
// recorded before anything is checked, so that it takes precedence.
func scan(args []string, commands []command) (line, *exit.StructuredError) {
	ln, err := read(args, commands)
	if err == nil {
		err = check(ln)
	}
	return ln, err
}

// read reads a command line as scan does, without the rules that need the
// whole command line. Without an error the line names a command.
func read(args []string, commands []command) (line, *exit.StructuredError) {
	ln := line{given: map[string][]string{}}
	options, passedOn := splitAtEndOfOptions(args)
	ln.help = helpRequested(options)

	var first *exit.StructuredError
	fail := func(err *exit.StructuredError) {
		if first == nil {
			first = err
		}
	}
	for i := 0; i < len(options); i++ {
		arg := options[i]
		switch {
		case strings.HasPrefix(arg, "--"):
			name, value, hasValue := strings.Cut(arg[2:], "=")
			opt, ok := findOption(ln.command, func(o option) bool { return o.name == name })
			switch {
			case !ok:
				fail(unknownOption("--"+name, ln.command))
			case !opt.kind.takesValue() && hasValue:
				fail(invalidValue(ln.command, fmt.Sprintf("--%s takes no value", name), "the option is a switch and was given the value "+quote(value)))
			case !opt.kind.takesValue():
				ln.give(name, "", i, i+1)
			case hasValue:
				ln.give(name, value, i, i+1)
			case i+1 < len(options):
				i++
				ln.give(name, options[i], i-1, i+1)
			default:
				fail(invalidValue(ln.command, fmt.Sprintf("--%s needs a value", name), "the option was given without its value <"+opt.value+">"))
			}
		case len(arg) > 1 && arg[0] == '-':
			for _, letter := range arg[1:] {
				opt, ok := findOption(ln.command, func(o option) bool { return o.short == string(letter) })
				if !ok {
					fail(unknownOption("-"+string(letter), ln.command))
					continue
				}
				ln.give(opt.name, "", i, i+1)
			}
		case ln.command == nil && ln.word == "":
			words := []string{arg}
			if ln.group != "" {
				words = []string{ln.group, arg}
			}
			switch cmd, ok := findWords(commands, words); {
			case ok:
				ln.command = &cmd
			case ln.group != "":
				ln.word, ln.wordAt = arg, i
				fail(unknownSubcommand(ln.group, arg, commands))
			case len(subcommands(commands, arg)) > 0:
				ln.group = arg
			default:
				ln.word, ln.wordAt = arg, i
				fail(unknownCommand(arg, commands))
			}
		default:
			ln.arguments = append(ln.arguments, arg)
		}
	}
	ln.arguments = append(ln.arguments, passedOn...)
	ln.passed = passedOn

	if first != nil {
		return ln, first
	}
	switch {
	case ln.command != nil:
		return ln, nil
	case ln.group != "":
		return ln, noSubcommand(ln.group, commands)
	default:
		return ln, noCommand()
	}
}

// applicable returns the error of a global option that the command does not
// accept.
func applicable(ln line) *exit.StructuredError {
	cmd := ln.command
	for _, opt := range globalOptions() {
		if len(ln.given[opt.name]) > 0 && !cmd.accepts(opt) {
			return &exit.StructuredError{
				Class:    exit.Usage,
				Code:     exit.UsageOptionNotApplicable,
				Message:  fmt.Sprintf("--%s does not apply to %s", opt.name, cmd.name),
				Cause:    fmt.Sprintf("the command %s does not accept the global option --%s", cmd.name, opt.name),
				Observed: nothingDone,
				Next:     helpOf(cmd),
			}
		}
	}
	if cmd.payload && slices.Contains(ln.given[optionOutput], outputJSON) {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageOptionNotApplicable,
			Message:  fmt.Sprintf("--%s %s does not apply to %s", optionOutput, outputJSON, cmd.name),
			Cause:    fmt.Sprintf("the output of the command %s is a text of its own, which has no JSON form", cmd.name),
			Observed: nothingDone,
			Next:     helpOf(cmd),
		}
	}
	return nil
}

// check applies the rules that need the whole command line.
func check(ln line) *exit.StructuredError {
	cmd := ln.command
	if err := applicable(ln); err != nil {
		return err
	}
	if len(ln.given[optionQuiet]) > 0 && len(ln.given[optionVerbose]) > 0 {
		return conflictingOptions(cmd, "--quiet and --verbose contradict each other", "both options were given")
	}
	for _, opt := range cmd.allOptions() {
		if opt.kind != kindValue {
			continue
		}
		values := ln.given[opt.name]
		for _, value := range values {
			if value != values[0] {
				return conflictingOptions(cmd,
					fmt.Sprintf("--%s was given more than once with different values", opt.name),
					fmt.Sprintf("the values are %s and %s", quote(values[0]), quote(value)))
			}
		}
		if len(values) > 0 && opt.check != nil {
			if reason := opt.check(values[0]); reason != "" {
				return invalidValue(cmd, fmt.Sprintf("%s is not a value of --%s", quote(values[0]), opt.name), reason+"; the option takes <"+opt.value+">")
			}
		}
	}
	given := len(ln.arguments)
	if cmd.passes {
		// The arguments after "--" belong to the command that the command
		// line passes them on to, and are not counted.
		given -= len(ln.passed)
	}
	switch {
	case given > 0 && cmd.maxArguments == 0:
		return unexpectedArgument(cmd, fmt.Sprintf("%s takes no argument", cmd.name), "the command line holds the argument "+quote(ln.arguments[0]))
	case given > cmd.maxArguments:
		return unexpectedArgument(cmd,
			fmt.Sprintf("%s takes at most %s", cmd.name, counted(cmd.maxArguments, "argument")),
			fmt.Sprintf("the command line holds %d arguments; the first that is not taken is %s", given, quote(ln.arguments[cmd.maxArguments])))
	}
	return nil
}

// counted returns a number with its unit, in the plural for a number other
// than one.
func counted(number int, unit string) string {
	if number == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(number) + " " + unit + "s"
}

// splitAtEndOfOptions separates the arguments before the first "--" from
// those after it.
func splitAtEndOfOptions(args []string) (options, passedOn []string) {
	for i, arg := range args {
		if arg == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// helpRequested reports whether --help or -h is among the options, alone or
// in a group of short forms.
func helpRequested(options []string) bool {
	for _, arg := range options {
		if arg == "--"+optionHelp {
			return true
		}
		if len(arg) > 1 && arg[0] == '-' && arg[1] != '-' && strings.Contains(arg, "h") {
			return true
		}
	}
	return false
}

// findOption returns the first option that the command line may hold at
// this point: a global option or, after a command, one of its own.
func findOption(cmd *command, match func(option) bool) (option, bool) {
	options := globalOptions()
	if cmd != nil {
		options = append(options, cmd.options...)
	}
	for _, opt := range options {
		if match(opt) {
			return opt, true
		}
	}
	return option{}, false
}

const nothingDone = "the command line was rejected before a configuration was loaded or a server was contacted; nothing was changed"

func noCommand() *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageMissingCommand,
		Message:  "no command was given",
		Cause:    "the command line names no command",
		Observed: nothingDone,
		Next:     helpOf(nil),
	}
}

// noSubcommand returns the error of a command line that names a command
// with subcommands and none of them.
func noSubcommand(group string, commands []command) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageMissingCommand,
		Message:  group + " needs a subcommand",
		Cause:    fmt.Sprintf("the command %s has the %s, and the command line names none", group, subcommandList(group, commands)),
		Observed: nothingDone,
		Next:     helpOfGroup(group),
	}
}

// unknownSubcommand returns the error of a word after a command with
// subcommands that is none of them.
func unknownSubcommand(group, word string, commands []command) *exit.StructuredError {
	var names []string
	for _, cmd := range subcommands(commands, group) {
		names = append(names, strings.TrimPrefix(cmd.name, group+" "))
	}
	message := fmt.Sprintf("%s is not a subcommand of %s", quote(word), group)
	if closest, ok := closestName(word, names); ok {
		message += "; the closest subcommand is " + quote(closest)
	}
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownCommand,
		Message:  message,
		Cause:    fmt.Sprintf("the command %s has the %s; subcommands are not abbreviated", group, subcommandList(group, commands)),
		Observed: nothingDone,
		Next:     helpOfGroup(group),
	}
}

// subcommandList names the subcommands of a command for a sentence, such
// as "subcommands validate and show".
func subcommandList(group string, commands []command) string {
	var names []string
	for _, cmd := range subcommands(commands, group) {
		names = append(names, strings.TrimPrefix(cmd.name, group+" "))
	}
	if len(names) == 1 {
		return "subcommand " + names[0]
	}
	return "subcommands " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// unknownCommand returns the error of a first word that is not a command.
func unknownCommand(word string, commands []command) *exit.StructuredError {
	message := quote(word) + " is not a command"
	if closest, ok := closestName(word, firstWords(commands)); ok {
		message += "; the closest command is " + quote(closest)
	}
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownCommand,
		Message:  message,
		Cause:    "this version of starshift has no command of that name; commands are not abbreviated",
		Observed: nothingDone,
		Next:     helpOf(nil),
	}
}

func unknownOption(typed string, cmd *command) *exit.StructuredError {
	options := globalOptions()
	where := "before the command"
	if cmd != nil {
		options = cmd.allOptions()
		where = "of " + cmd.name
	}
	var names []string
	for _, opt := range options {
		names = append(names, "--"+opt.name)
	}
	message := typed + " is not an option " + where
	if closest, ok := closestName(typed, names); ok {
		message += "; the closest option is " + closest
	}
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownOption,
		Message:  message,
		Cause:    "no option of that name is accepted at this place; options are not abbreviated",
		Observed: nothingDone,
		Next:     helpOf(cmd),
	}
}

func invalidValue(cmd *command, message, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageInvalidValue,
		Message:  message,
		Cause:    cause,
		Observed: nothingDone,
		Next:     helpOf(cmd),
	}
}

// unexpectedArgument returns the error of an argument that the command
// does not take.
func unexpectedArgument(cmd *command, message, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnexpectedArgument,
		Message:  message,
		Cause:    cause,
		Observed: nothingDone,
		Next:     helpOf(cmd),
	}
}

func conflictingOptions(cmd *command, message, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageConflictingOptions,
		Message:  message,
		Cause:    cause,
		Observed: nothingDone,
		Next:     helpOf(cmd),
	}
}

// helpOf returns the next action of a usage error: the command line that
// prints the help of the command concerned.
func helpOf(cmd *command) []exit.Action {
	if cmd == nil {
		return []exit.Action{{Action: "see the list of commands", Command: "starshift --help"}}
	}
	return []exit.Action{{Action: "see the help of the command", Command: "starshift " + cmd.name + " --help"}}
}

// helpOfGroup returns the next action of a usage error about the
// subcommand of a command: the command line that lists its subcommands.
func helpOfGroup(group string) []exit.Action {
	return []exit.Action{{Action: "see the subcommands of " + group, Command: "starshift " + group + " --help"}}
}

func quote(s string) string {
	return fmt.Sprintf("%q", s)
}
