package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/audit"
	checks "github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

// commandServerSetup is the command that prepares servers.
const commandServerSetup = commandServer + " setup"

// The options of the command server setup.
const (
	optionApply             = "apply"
	optionGrantDockerAccess = "grant-docker-access"
)

// schemaServerSetup identifies the document of the command server setup.
const schemaServerSetup output.Schema = "server-setup/v1"

// setupDeadline is the time that the setup script may take on one server
// (docs/spec/02-servers-and-ssh.md, HST-038).
const setupDeadline = 15 * time.Minute

// The steps of the work of server setup --apply on one server, each a
// sentence with a place for the name of the server.
const (
	stepSetupRoot   = "the right to run the setup script as root was being established on the server %s"
	stepSetupScript = "the setup script was running on the server %s"
)

// notPrepared is the observed state of a server that the command did not
// change.
const notPrepared = "nothing was changed on the server"

func serverSetupCommand() command {
	return command{
		name:     commandServerSetup,
		group:    groupServers,
		purpose:  "Show or run the steps that prepare servers",
		synopsis: "starshift server setup [--servers <selection>] [--apply] [--yes] [--grant-docker-access] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Determines what the selected servers lack and provides the steps that\n" +
			"supply it. Without --apply it changes nothing: for each server it\n" +
			"connects, evaluates the items of server check and writes the pending\n" +
			"steps to standard output as one POSIX shell script that a person can\n" +
			"read and run as root on that server; every other message goes to\n" +
			"standard error. With several servers the scripts follow one another in\n" +
			"the order of the inventory; select one server to save its script. The\n" +
			"steps: refresh the package lists and install ca-certificates and curl;\n" +
			"store the key that signs the packages of Docker; write the package\n" +
			"source of Docker; install Docker Engine and verify it; with\n" +
			"--grant-docker-access, add the account to the group of the Docker\n" +
			"socket, which grants access equivalent to root; create the state\n" +
			"directory /var/lib/starshift, or give one that exists the owner root,\n" +
			"the group of the Docker socket and the mode 2770, after the command has\n" +
			"stated what it found; complete it for the engine of the server.\n" +
			"Docker Engine is installed on Debian 13, Ubuntu 24.04 and Ubuntu 26.04\n" +
			"without an engine and without a conflicting package; an installed\n" +
			"engine is never upgraded or replaced.\n" +
			"With --apply the command runs the script of each server on that server\n" +
			"as root, one server after another: directly when the account is root,\n" +
			"otherwise through sudo -n. It never asks for, accepts, stores or sends a\n" +
			"password for sudo: where sudo needs one, permits the account nothing or\n" +
			"is not installed, nothing is changed on that server, and the error says\n" +
			"which it is. It shows the scripts and asks for a confirmation before the\n" +
			"first change; --yes answers it. After the script it opens a new\n" +
			"connection, records the engine identity where the project has none and\n" +
			"evaluates the items again. The script stops at the first step that\n" +
			"fails, completed steps are not undone, and running the command again\n" +
			"continues with the pending steps. The command takes no lock.",
		options: []option{
			{name: optionApply, kind: kindSwitch, def: "off", meaning: "Run the steps on the servers"},
			{name: optionGrantDockerAccess, kind: kindSwitch, def: "off", meaning: "Include the step that adds the account to the group of the Docker socket"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "With --apply: skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "the whole inventory"},
		examples: []string{
			"starshift server setup",
			"starshift server setup --servers web1 > setup-web1.sh",
			"starshift server setup --apply --yes",
			"starshift server setup --servers web1 --apply --grant-docker-access",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "No step is pending on any selected server; with --apply, all steps ran or nothing was pending, and no finding is blocking afterwards"},
			{class: exit.Failed, when: "With --apply: a step failed on a server, which includes a refusal by the script, or the audit entry of the start could not be written; the limit of --timeout was reached; without --apply: the script could not be written"},
			{class: exit.Usage, when: "The command line or the selection of servers is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "A server could not be reached; with --apply, no step ran on any server: the confirmation was declined or could not be asked, the script cannot run as root, or a server lacks something for which the command provides no step"},
			{class: exit.Partial, when: "With --apply: the outcome on a server is not known, or the steps ran on one server and failed or did not start on another"},
			{class: exit.LiveWithFailures, when: "With --apply: the setup is complete on every server, and a later step failed, such as an audit entry or writing the result"},
			{class: exit.ProblemsFound, when: "Without --apply: steps are pending, or something is missing for which the command provides no step; with --apply: all steps ran, and a finding is still blocking"},
		}, signalClasses("the command before every selected server was settled")...),
		documents: []output.Declaration{{
			Schema:      schemaServerSetup,
			Description: "The result of the command server setup: for each selected server the pending steps of the setup script and the script, what is missing without a step, whether the script ran, and the items of the server.",
			Type:        reflect.TypeFor[serverSetupDocument](),
		}},
		run: runServerSetup,
	}
}

// setupServerEntry is one selected server in the document of server
// setup.
type setupServerEntry struct {
	Name    string       `json:"name"`
	Outcome serverResult `json:"outcome"`
	// Account is the account that the configuration names, or null where
	// the SSH configuration of the operator determines it.
	Account *string `json:"account"`
	Address string  `json:"address"`
	// Steps holds the numbers of the steps that were pending when the
	// server was examined, in the order in which the script runs them.
	Steps []int `json:"steps"`
	// Script is the setup script of the server, or null where no step was
	// pending or the server was not examined.
	Script *string `json:"script"`
	// Applied states that the script ran to its end on the server.
	Applied bool `json:"applied"`
	// Notes holds the statements about what the command provides no
	// installation step for.
	Notes []string `json:"notes"`
	// Missing holds the blocking findings that no pending step supplies.
	Missing []findingEntry `json:"missing"`
	// Ready states that no finding of the server is blocking: before the
	// steps without --apply, and after them with it.
	Ready bool `json:"ready"`
	// Findings holds the items of the server: as they were found, or with
	// --apply as they are after the steps.
	Findings []findingEntry `json:"findings"`
}

// serverSetupDocument is the JSON document of the command server setup.
type serverSetupDocument struct {
	output.Document
	// Apply states that the option --apply was given.
	Apply   bool               `json:"apply"`
	Servers []setupServerEntry `json:"servers"`
}

// setupOptions is what the command line asks of server setup.
type setupOptions struct {
	apply bool
	grant bool
	yes   bool
	skip  []string
}

// setupServer is the work of server setup on one server.
type setupServer struct {
	*examination
	// steps holds the pending steps, and text the script that holds them,
	// empty where none is pending.
	steps script.SetupSteps
	text  string
	// notes states what the command provides no installation step for.
	notes []string
	// missing holds the blocking findings that no pending step supplies.
	missing []checks.Finding
	// refusal is the reason why nothing is done on the server: it was not
	// reached, it could not be examined, a prerequisite of HST-046 is not
	// met, or the script cannot run as root.
	refusal *exit.StructuredError
	// root runs the setup script as root. sudo states that it does so
	// through sudo.
	root *runner.Runner
	sudo bool
	// otherEngine states, for a state directory that was set up for
	// another engine, what was found. The confirmation says so.
	otherEngine string
	// otherRights states, for a state directory that exists with another
	// owner, another group or another mode than a state directory has,
	// what was found. The notes and the confirmation say so: step 6
	// corrects such a directory, and never without the statement.
	otherRights string
	// started states that the script was started, and applied that it
	// ran to its end. failure is the error of a script that did not.
	// unknown states that the outcome of the script is not known.
	started bool
	applied bool
	unknown bool
	failure *exit.StructuredError
	// audited states that the start entry of the audit log was written,
	// and began is the moment before it.
	audited bool
	// endMissing is the error of the end entry that was not written, or
	// nil.
	endMissing error
	began      time.Time
	// after holds the items of the server after the steps, with --apply.
	after *examination
}

func runServerSetup(a *app, cmd *cobra.Command) error {
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	options := setupOptions{
		apply: flag(optionApply),
		grant: flag(optionGrantDockerAccess),
		yes:   len(a.line.given[optionYes]) > 0,
		skip:  a.line.given[optionSkipHook],
	}
	// The options --yes and --skip-hook belong to the run of the steps and
	// have no effect without --apply. What a run needs and this version
	// does not hold is refused before a server is contacted.
	if options.apply && len(options.skip) > 0 {
		return setupNotBuilt(setupUnbuilt(nil, options.skip))
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		if options.apply {
			if parts := setupUnbuilt(r.effective, options.skip); len(parts) > 0 {
				return setupNotBuilt(parts)
			}
		}
		names := make([]string, 0, len(r.servers))
		for _, server := range r.servers {
			names = append(names, server.Name)
		}
		_ = a.messages.Notice(fmt.Sprintf("Examining %s: %s.", counted(len(names), "server"), strings.Join(names, ", ")))
		contacts, err := r.connect(ctx)
		if err != nil {
			return err
		}
		examinations, notes, err := r.examine(ctx, contacts)
		if err != nil {
			return err
		}
		for _, note := range notes {
			_ = a.messages.Notice(note)
		}
		s := &setupRun{a: a, r: r, options: options}
		for _, x := range examinations {
			s.servers = append(s.servers, planSetup(x, options.grant))
		}
		if options.apply && ctx.Err() == nil {
			s.apply(ctx)
		}
		// The connections are closed and the runtime directory is removed
		// before the result is reported, also after a signal.
		if closeErr := r.close(ctx); closeErr != nil {
			_ = a.messages.Warning(fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", closeErr))
		}
		return s.end(ctx)
	})
}

// setupUnbuilt names what a run of the steps needs that this version
// does not hold yet: hook entries at the hook points that the command
// runs (docs/spec/13-hooks.md, HKS-004), and the option that skips them.
func setupUnbuilt(effective *config.Effective, skip []string) []string {
	var parts []string
	if len(skip) > 0 {
		parts = append(parts, "--"+optionSkipHook+": hook entries")
	}
	for _, point := range []string{"on-failure", "finally"} {
		if effective != nil && filled(valueAt(effective.Document, "hooks", point)) {
			parts = append(parts, "the key hooks."+point+": hook entries, which a run of the steps would start")
		}
	}
	return parts
}

// setupNotBuilt returns the refusal of a run of the steps that needs a
// part which this version does not hold yet. No server was contacted.
func setupNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SetupNotBuilt,
		Message:  "server setup --apply needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next: []exit.Action{{
			Action:  "remove what the cause names from the command line or the configuration, or run the script that the command prints without --" + optionApply + " as root on the server",
			Command: "starshift " + commandServerSetup,
		}},
	}
}

// stepsText names steps in a sentence: "step 6", "steps 6 and 7".
func stepsText(steps script.SetupSteps) string {
	list := steps.List()
	numbers := make([]string, 0, len(list))
	for _, step := range list {
		numbers = append(numbers, strconv.Itoa(int(step)))
	}
	switch len(numbers) {
	case 0:
		return "no step"
	case 1:
		return "step " + numbers[0]
	}
	return "steps " + strings.Join(numbers[:len(numbers)-1], ", ") + " and " + numbers[len(numbers)-1]
}

// planSetup determines what server setup does on one server, from its
// examination: the prerequisites of HST-046, the pending steps of
// HST-047 with their script, what the command provides no installation
// step for, and what is missing without a step (HST-045).
func planSetup(x *examination, grant bool) *setupServer {
	s := &setupServer{examination: x}
	name := x.server.Name
	switch {
	case !x.done && x.err != nil:
		s.refusal = x.err
		return s
	case !x.done:
		// The end of the work stopped the server: the error of that end is
		// the error of the command.
		return s
	}
	e := x.examined
	if cause := errors.Join(e.Failed, e.SurveyErr); cause != nil {
		s.refusal = &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.PlatformTools,
			Message:  fmt.Sprintf("the server %s could not be examined, so its steps are not known", name),
			Scope:    exit.Scope{Server: name},
			Cause:    "a fixed script that reads the server failed: " + lock.Shown(cause.Error()),
			Observed: notPrepared,
			Next:     []exit.Action{{Action: "check that Bash 4.0 or later is installed on the server and that a session prints nothing of its own", Command: "starshift " + commandServerCheck + " --servers " + name}},
		}
		return s
	}
	survey := e.Survey
	var lacking []string
	if survey.OSType != "Linux" {
		lacking = append(lacking, "the operating system is "+quote(survey.OSType)+", not Linux")
	}
	if survey.Architecture != "x86_64" && survey.Architecture != "aarch64" {
		lacking = append(lacking, "the architecture is "+quote(survey.Architecture)+", neither x86_64 nor aarch64")
	}
	if !survey.Shell {
		lacking = append(lacking, "the search path of the account holds no shell sh")
	}
	if len(lacking) > 0 {
		s.refusal = &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SetupPlatformUnsupported,
			Message:  fmt.Sprintf("server setup does not prepare the server %s", name),
			Scope:    exit.Scope{Server: name},
			Cause:    strings.Join(lacking, "; "),
			Observed: notPrepared,
			Next:     []exit.Action{{Action: "use a Linux server on x86_64 or aarch64 with a POSIX shell as sh"}},
		}
		return s
	}

	facts := checks.SetupFacts(e, grant)
	s.steps = script.PendingSetupSteps(facts)
	if !s.steps.Empty() {
		s.text = script.SetupScript(s.steps).Text()
	}
	findings := x.findings()
	s.missing = checks.Uncovered(findings, s.steps)
	for _, f := range findings {
		if f.ID == checks.StateDirectory && f.Condition == checks.ConditionOtherEngine {
			s.otherEngine = f.Observed
		}
	}

	conflicts := checks.Conflicts(survey)
	switch {
	case s.steps.Has(script.SetupEngine):
	case !facts.EngineInstalled && !checks.TierOne(survey):
		s.notes = append(s.notes, fmt.Sprintf("%s is outside Tier 1 (distribution %s, version %s): steps 5 to 7 only; Docker Engine is to be installed by the means of the platform",
			name, quote(survey.OSID), quote(survey.OSVersion)))
	case !facts.EngineInstalled && !survey.Dpkg:
		s.notes = append(s.notes, name+" has no package database of dpkg: no installation step; Docker Engine is to be installed by the means of the platform")
	case !facts.EngineInstalled && len(conflicts) > 0:
		s.notes = append(s.notes, fmt.Sprintf("%s holds packages that conflict with the packages of Docker (%s): no installation step; upgrading or replacing these packages is left to the administrator of the server",
			name, strings.Join(conflicts, ", ")))
	case facts.EngineInstalled:
		var unmet []string
		for _, f := range s.missing {
			if strings.HasPrefix(f.ID, "docker.") {
				unmet = append(unmet, f.ID)
			}
		}
		if len(unmet) > 0 {
			s.notes = append(s.notes, fmt.Sprintf("%s holds a Docker Engine that does not meet the requirements (%s): no installation step; upgrading or replacing the engine is left to the administrator of the server",
				name, strings.Join(unmet, ", ")))
		}
		if len(conflicts) > 0 {
			s.notes = append(s.notes, fmt.Sprintf("%s holds packages that conflict with the packages of Docker (%s): they are left as they are", name, strings.Join(conflicts, ", ")))
		}
	}
	if grant && survey.EUID == 0 {
		s.notes = append(s.notes, name+": the account is root, for which the step that grants access to the Docker socket is never provided")
	}
	if found := checks.FoundRights(e.Facts); found != "" && s.steps.Has(script.SetupDirectory) {
		s.otherRights = found
		s.notes = append(s.notes, fmt.Sprintf("%s holds a state directory %s with other access rights than a state directory has: %s. "+
			"Step 6 gives it and its directory of the lock files the owner root, the group of the Docker socket and the mode %s, and touches nothing below them: what another account wrote there while the rights were wider is not examined",
			name, state.Dir, lock.Shown(found), checks.StateMode))
	}
	return s
}

// setupRun is one run of server setup.
type setupRun struct {
	a       *app
	r       *remote
	options setupOptions
	servers []*setupServer
	// operation is the operation identifier of a run with --apply.
	operation string
	// asked is the error of a confirmation that was declined or could
	// not be asked, or nil.
	asked *exit.StructuredError
}

// place returns the server in the form of HST-008.
func (s *setupServer) place() string {
	if s.server.User == "" {
		return fmt.Sprintf("%s (%s, account from the SSH configuration)", s.server.Name, s.server.Host)
	}
	return fmt.Sprintf("%s (%s@%s)", s.server.Name, s.server.User, s.server.Host)
}

// apply runs the pending steps on the servers (HST-048): it establishes
// how the script runs as root on each server with pending steps, shows
// the scripts, asks for the confirmation, runs the script of each server
// in the order of the inventory, opens a new connection to each, and
// evaluates the items of every reached server again.
func (s *setupRun) apply(ctx context.Context) {
	a := s.a
	// Two servers that report one engine identity are two entries of the
	// inventory that reach one server, or servers of one machine image:
	// nothing is changed on any server (HST-035).
	for _, server := range s.servers {
		if shared := server.examined.Identity; server.done && shared.Blocking() && strings.Contains(shared.Observed, "report the same engine identity") {
			s.asked = shared.Refusal()
			s.asked.Scope.Server = ""
			return
		}
	}
	var targets []*setupServer
	for _, server := range s.servers {
		if server.refusal != nil || !server.done || server.steps.Empty() {
			continue
		}
		if server.elevate(ctx); server.refusal == nil && !server.stopped {
			targets = append(targets, server)
		}
	}
	if len(targets) == 0 || ctx.Err() != nil {
		return
	}

	if !s.confirm(ctx, targets) {
		return
	}
	operation, err := lock.NewOperation()
	if err != nil {
		s.asked = structured(fmt.Errorf("create the operation identifier: %w", err))
		return
	}
	s.operation = operation
	names := make([]string, 0, len(targets))
	for _, server := range targets {
		names = append(names, server.server.Name)
	}
	described := audit.Operation{
		ID:          operation,
		Kind:        audit.KindServerSetup,
		Servers:     names,
		Operator:    a.operatorOf(),
		ToolVersion: a.inv.Build.Version,
	}
	for _, server := range targets {
		if ctx.Err() != nil {
			server.stopOpen(ctx)
			continue
		}
		s.applyOne(ctx, server, described)
	}

	// The items are evaluated again on every server that has a
	// connection, and the engine identities are recorded where the
	// project has none (HST-048, steps 6 and 7).
	if ctx.Err() != nil {
		return
	}
	var again []*contact
	var owners []*setupServer
	for _, server := range s.servers {
		if server.done && server.connection != nil && !server.unknown {
			again = append(again, &contact{server: server.server, started: true, connection: server.connection})
			owners = append(owners, server)
		}
	}
	examinations, notes, err := s.r.examine(ctx, again)
	if err != nil {
		_ = a.messages.Warning(fmt.Sprintf("the servers could not be examined again: %v", err))
		return
	}
	for _, note := range notes {
		_ = a.messages.Notice(note)
	}
	for i, x := range examinations {
		owners[i].after = x
		if x.stopped {
			// The end of the work ended the second examination.
			owners[i].stopped, owners[i].step, owners[i].cut = true, x.step, x.cut
		}
	}
	for _, server := range targets {
		s.auditEnd(ctx, server, described)
	}
}

// elevate establishes how the setup script runs as root on the server:
// directly for the account root, and otherwise through sudo, which must
// start the shell without a password. Where it does not, nothing is
// changed on the server (HST-046, HST-048).
func (s *setupServer) elevate(ctx context.Context) {
	name := s.server.Name
	if s.examined.Survey.EUID == 0 {
		direct, err := runner.New(s.connection)
		if err != nil {
			s.fail(ctx, err, stepSetupRoot)
			return
		}
		s.root = direct
		return
	}
	through, err := runner.NewRoot(s.connection)
	if err != nil {
		s.fail(ctx, err, stepSetupRoot)
		return
	}
	euid, err := script.Probe(ctx, through)
	var printed *script.OutputError
	switch {
	case err == nil && euid == 0:
		s.root, s.sudo = through, true
	case err == nil:
		s.refusal = rootUnavailable(name, fmt.Sprintf("sudo -n started the shell as the user %d, not as root", euid))
	case errors.As(err, &printed):
		s.refusal = rootUnavailable(name, rootCause(printed))
	default:
		s.fail(ctx, err, stepSetupRoot)
	}
}

// rootCause states why sudo -n did not start the shell as root for an
// account that is not root, from the answer of the probe: sudo is not
// installed, it needs a password, or it permits the account nothing. The
// answer of the session follows, so that a line of sudo that starshift
// does not know is still shown.
func rootCause(printed *script.OutputError) string {
	reason := "sudo -n did not start the shell"
	switch script.RootRefusal(printed) {
	case script.RootNotInstalled:
		reason = "sudo is not installed on the server, or the search path of the account does not hold it"
	case script.RootPasswordNeeded:
		reason = "a password is needed: sudo -n runs nothing where it would have to ask for one, and it gives the same answer to an account that none of its rules permits to run the shell"
	case script.RootNotPermitted:
		reason = "no rule of sudo permits the account to run the shell as root"
	}
	return "the account is not root, and " + reason + ": " + printed.Error()
}

// rootUnavailable returns the refusal of a server on which the setup
// script cannot run as root.
func rootUnavailable(server, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SetupRootUnavailable,
		Message:  fmt.Sprintf("the setup script cannot run as root on the server %s", server),
		Scope:    exit.Scope{Server: server},
		Cause:    cause,
		Observed: notPrepared + "; starshift never asks for, accepts, stores or sends a password for sudo",
		Next: []exit.Action{{
			Action:  "run the printed script as root on the server, or permit sudo without a password for the account, then run the command again",
			Command: "starshift " + commandServerSetup + " --servers " + server,
		}},
	}
}

// confirm shows the scripts and the impact and obtains the confirmation
// (HST-048, step 2; docs/spec/15-cli-and-output.md, CLI-014). It reports
// whether the steps run.
func (s *setupRun) confirm(ctx context.Context, targets []*setupServer) bool {
	a := s.a
	impact := []string{fmt.Sprintf("Project %s, environment %s.", s.r.config.Project, s.r.environment)}
	var names []string
	for _, server := range targets {
		names = append(names, server.server.Name)
		how := "directly, because the account is root"
		if server.sudo {
			how = "through sudo -n"
		}
		impact = append(impact, fmt.Sprintf("Setup script for %s, %s, to run as root %s:", server.place(), stepsText(server.steps), how))
		for _, line := range strings.Split(strings.TrimSuffix(server.text, "\n"), "\n") {
			impact = append(impact, "    "+line)
		}
		if server.otherEngine != "" {
			impact = append(impact, fmt.Sprintf("On %s the state directory is set up for the engine that answers: %s.", server.server.Name, server.otherEngine))
		}
		if server.otherRights != "" {
			impact = append(impact, fmt.Sprintf("On %s the state directory %s and its directory of the lock files receive the owner root, the group of the Docker socket and the mode %s. Found: %s. Nothing below them is touched.",
				server.server.Name, state.Dir, checks.StateMode, lock.Shown(server.otherRights)))
		}
	}
	impact = append(impact, "Nothing is removed, stopped, interrupted or deleted, and no installed package is upgraded or replaced. Completed steps are not undone.")
	stdin := a.inv.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	answer, err := output.AskContext(ctx, output.Confirmation{
		Impact:   impact,
		Question: fmt.Sprintf("Run the setup script as root on %s?", servers(names)),
		Preset:   s.options.yes,
	}, a.settings.Interactive, stdin, a.inv.Stderr)
	switch {
	case ctx.Err() != nil:
		for _, server := range targets {
			server.stopOpen(ctx)
		}
		return false
	case answer.Confirms():
		return true
	case err != nil:
		s.asked = structured(err)
		if s.asked.Observed == "" || s.asked.Code == exit.InternalUnexpected {
			s.asked.Observed = "no server was changed"
		}
	}
	return false
}

// applyOne runs the setup script on one server as root and shows what
// the script prints, each line with the name of the server. Then it
// closes the shared connection and opens a new one, so that a new group
// membership takes effect (HST-048, steps 3 to 5).
func (s *setupRun) applyOne(ctx context.Context, server *setupServer, described audit.Operation) {
	a := s.a
	name := server.server.Name
	server.began = a.inv.Now()
	scripts, err := runner.New(server.connection)
	if err != nil {
		server.fail(ctx, err, stepSetupScript)
		return
	}
	// The start entry is written on a server whose state directory exists
	// and takes it (STA-025): a first setup leaves an end entry alone.
	if checks.DirectoryWritable(server.examined.Facts, server.examined.Survey) {
		if err := audit.Start(ctx, s.auditServer(server, scripts), described); err != nil {
			if _, ended := stop.Reason(ctx); ended {
				server.fail(ctx, err, stepSetupScript)
				return
			}
			server.failure = &exit.StructuredError{
				Class:    exit.Failed,
				Code:     exit.AuditStartFailed,
				Message:  fmt.Sprintf("the start of the setup could not be entered in the audit log of the server %s", name),
				Scope:    exit.Scope{Server: name},
				Cause:    lock.Shown(err.Error()),
				Observed: notPrepared,
				Next:     []exit.Action{{Action: "check the server, then run the command again", Command: "starshift " + commandServerCheck + " --servers " + name}},
			}
			return
		}
		server.audited = true
	}

	_ = a.messages.Notice(fmt.Sprintf("%s: running the setup script, %s.", name, stepsText(server.steps)))
	limit := setupDeadline
	if a.inv.setupLimit > 0 {
		limit = a.inv.setupLimit
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	server.started = true
	stream, err := server.root.Start(limited, script.SetupScript(server.steps), nil)
	if err != nil {
		server.settle(ctx, limited, limit, err)
	} else {
		_ = stream.CloseInput()
		lines := bufio.NewScanner(stream)
		lines.Buffer(make([]byte, 0, 4096), 64<<10)
		for lines.Scan() {
			// The line is output of the script on a server and is shown
			// with its control characters replaced.
			_ = a.messages.Notice(fmt.Sprintf("%s: %s", name, lock.Shown(lines.Text())))
		}
		// What follows a line that is too long is read to its end, so that
		// the script never waits for a reader.
		_, _ = io.Copy(io.Discard, stream)
		out, err := stream.Wait()
		for _, line := range strings.Split(strings.TrimSuffix(string(out.Stderr), "\n"), "\n") {
			if line != "" {
				_ = a.messages.Notice(fmt.Sprintf("%s: %s", name, lock.Shown(line)))
			}
		}
		switch {
		case err != nil:
			server.settle(ctx, limited, limit, err)
		case out.Status == 0:
			server.applied = true
		default:
			server.failure = scriptFailure(name, out)
		}
	}
	if server.unknown || server.stopped {
		return
	}

	// A new connection, so that a new group membership takes effect.
	if err := server.connection.Close(context.WithoutCancel(ctx)); err != nil {
		_ = a.messages.Warning(fmt.Sprintf("the connection to the server %s could not be closed in an orderly way: %v", name, err))
	}
	server.connection = nil
	result := s.r.dialer.ConnectAll(ctx, []transport.Target{{Server: name, Agent: server.server.Identity.IsZero()}})[0]
	if result.Err != nil {
		_ = a.messages.Warning(fmt.Sprintf("no new connection to the server %s could be opened after the setup script, so its items were not evaluated again: %v", name, result.Err))
		return
	}
	server.connection = result.Connection
}

// settle settles a server whose script did not end with a status: the
// connection ended, the deadline of the script passed, or a signal or the
// limit of --timeout ended the work. The script may still run on the
// server, and its outcome is not known.
func (s *setupServer) settle(ctx, limited context.Context, limit time.Duration, err error) {
	name := s.server.Name
	s.unknown = true
	var lost *transport.ConnectionLostError
	switch _, ended := stop.Reason(ctx); {
	case ended:
		s.fail(ctx, err, stepSetupScript)
		s.cut = true
	case errors.As(err, &lost):
		s.failure = lost.Structured(true, "the setup script of server setup")
		s.failure.Observed += "; the setup script may still run on the server"
		s.failure.Next = []exit.Action{{Action: "wait until the script has ended on the server, then check the server", Command: "starshift " + commandServerCheck + " --servers " + name}}
	default:
		cause := lock.Shown(err.Error())
		if errors.Is(limited.Err(), context.DeadlineExceeded) {
			cause = fmt.Sprintf("the setup script did not end within its deadline of %s", limit)
		}
		s.failure = &exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.SetupOutcomeUnknown,
			Message:  fmt.Sprintf("the outcome of the setup script on the server %s is not known", name),
			Scope:    exit.Scope{Server: name},
			Cause:    cause,
			Observed: "the session of the script was ended on this machine; the script may still run on the server, and what it changed is not known",
			Next:     []exit.Action{{Action: "wait until the script has ended on the server, then check the server", Command: "starshift " + commandServerCheck + " --servers " + name}},
		}
	}
}

// scriptFailure returns the error of a setup script that ended with a
// status other than zero: a refusal by the script with the status 82, and
// a failure otherwise (HST-047). The cause is the line of the script that
// states it.
func scriptFailure(server string, out script.Output) *exit.StructuredError {
	line := func(prefix string) string {
		found := ""
		for _, text := range strings.Split(string(out.Stderr), "\n") {
			if strings.HasPrefix(text, prefix) {
				found = text
			}
		}
		return lock.Shown(found)
	}
	e := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.SetupStepFailed,
		Message:  fmt.Sprintf("a step of the setup script failed on the server %s", server),
		Scope:    exit.Scope{Server: server},
		Cause:    line("failed:"),
		Observed: "the script stopped at this step; the steps that completed before are not undone, and later steps did not run",
		Next:     []exit.Action{{Action: "correct the cause on the server, then run the command again: it continues with the pending steps", Command: "starshift " + commandServerSetup + " --apply --servers " + server}},
	}
	if out.Status == 82 {
		e.Code = exit.SetupStepRefused
		e.Message = fmt.Sprintf("the setup script refused a step on the server %s", server)
		e.Cause = line("refused:")
		e.Next = []exit.Action{{Action: "what the cause names is left to the administrator of the server; when it is settled, run the command again", Command: "starshift " + commandServerSetup + " --apply --servers " + server}}
	}
	if e.Cause == "" {
		e.Cause = fmt.Sprintf("the script ended with the status %d and without a line that states why", out.Status)
	}
	return e
}

// auditServer returns the server as the audit log is written on it.
func (s *setupRun) auditServer(server *setupServer, scripts *runner.Runner) audit.Server {
	account := server.examined.Survey.Account
	if account == "" {
		account = server.server.User
	}
	if account == "" {
		account = output.Unknown
	}
	return audit.Server{Name: server.server.Name, Account: account, Runner: scripts}
}

// outcomeOf returns the result of the work on the server and the exit
// class that the server leads to on its own (HST-048).
func (s *setupRun) outcomeOf(server *setupServer) (serverResult, exit.Class) {
	switch {
	case server.unknown:
		return resultUnknown, exit.Partial
	case server.failure != nil:
		return resultFailed, exit.Failed
	case server.stopped && server.started:
		return resultFailed, exit.Failed
	case server.refusal != nil, server.stopped, !server.done:
		return resultNotStarted, exit.Refused
	case !s.options.apply:
		if !server.steps.Empty() || len(server.missing) > 0 {
			return resultSucceeded, exit.ProblemsFound
		}
		return resultSucceeded, exit.Success
	case !server.steps.Empty() && !server.applied:
		// The confirmation was declined or could not be asked.
		return resultNotStarted, exit.Refused
	case server.steps.Empty() && len(server.missing) > 0:
		return resultNotStarted, exit.Refused
	}
	// The closing check decides: the items after the steps where the
	// script ran, and otherwise the items as they were found, because
	// nothing was changed.
	findings := server.findings()
	switch evaluated := server.after != nil && len(server.after.findings()) > 0; {
	case evaluated:
		findings = server.after.findings()
	case server.applied:
		return resultSucceeded, exit.ProblemsFound
	}
	if blocking, _ := counts(findings); blocking > 0 {
		return resultSucceeded, exit.ProblemsFound
	}
	return resultSucceeded, exit.Success
}

// auditEnd writes the end entry of the audit log of a server whose
// script was started, where its state directory exists and takes the
// entry at that moment (STA-025). A failure is a warning, and a setup that
// is complete on every server then ends with exit class 6 (CLI-029).
func (s *setupRun) auditEnd(ctx context.Context, server *setupServer, described audit.Operation) {
	if !server.started || server.connection == nil || server.after == nil || !server.after.done {
		return
	}
	if !checks.DirectoryWritable(server.after.examined.Facts, server.after.examined.Survey) {
		return
	}
	scripts, err := runner.New(server.connection)
	if err != nil {
		return
	}
	outcome, class := s.outcomeOf(server)
	result := audit.Result{Outcome: audit.Succeeded, ExitClass: class, Duration: s.a.inv.Now().Sub(server.began)}
	if outcome != resultSucceeded {
		result.Outcome = audit.Failed
	}
	if server.failure != nil {
		result.Error = server.failure.Code
	}
	if err := audit.End(context.WithoutCancel(ctx), s.auditServer(server, scripts), described, result); err != nil {
		server.endMissing = err
	}
}

// end reports the result of the run and returns the error that carries
// the exit class of the command.
//
// Without --apply the class is 4 where a server could not be reached,
// otherwise 7 where a step is pending or something is missing, and
// otherwise 0 (HST-045). With --apply it follows from the outcomes of all
// servers (CLI-029): 5 where an outcome is not known, or where the steps
// ran on one server and failed or did not start on another; 1 where a
// step failed and no script ran to its end; 4 where no step ran and a
// server was refused; 7 where a finding is blocking after the steps; and
// otherwise 0.
func (s *setupRun) end(ctx context.Context) error {
	a := s.a
	contacts := make([]*contact, 0, len(s.servers))
	for _, server := range s.servers {
		contacts = append(contacts, server.contact)
	}
	running := ""
	if slices.ContainsFunc(s.servers, func(server *setupServer) bool { return server.cut }) {
		running = "; a script that was running on a server may still run there"
	}
	var errs []*exit.StructuredError
	ended := stopErrorOf(ctx, contacts, "the work on the server was not completed"+running, "the work on these servers was not completed"+running)
	if ended != nil {
		errs = append(errs, ended)
	}
	if s.asked != nil {
		errs = append(errs, s.asked)
	}
	var applied, failed, unknown, refused, problems int
	var pending []string
	for _, server := range s.servers {
		_, class := s.outcomeOf(server)
		switch {
		case server.failure != nil:
			errs = append(errs, server.failure)
		case server.refusal != nil:
			errs = append(errs, server.refusal)
		}
		switch class {
		case exit.Partial:
			unknown++
		case exit.Failed:
			failed++
		case exit.Refused:
			refused++
		case exit.ProblemsFound:
			problems++
			pending = append(pending, s.pendingText(server))
		default:
		}
		if server.applied {
			applied++
		}
	}
	class := exit.Success
	switch {
	case ended != nil:
		class = ended.Class
	case unknown > 0, applied > 0 && (failed > 0 || refused > 0):
		class = exit.Partial
	case failed > 0:
		class = exit.Failed
	case refused > 0:
		class = exit.Refused
	case problems > 0:
		class = exit.ProblemsFound
	}
	if problems > 0 {
		errs = append(errs, s.problemsError(pending))
	}
	complete := class == exit.Success
	for _, server := range s.servers {
		if server.endMissing == nil {
			continue
		}
		name := server.server.Name
		if !complete {
			_ = a.messages.Warning(fmt.Sprintf("the end of the setup could not be entered in the audit log of the server %s: %s", name, lock.Shown(server.endMissing.Error())))
			continue
		}
		class = exit.LiveWithFailures
		errs = append(errs, &exit.StructuredError{
			Class:    class,
			Code:     exit.AuditEndFailed,
			Message:  "the end of the setup could not be entered in the audit log of the server " + name,
			Scope:    exit.Scope{Server: name, Operation: s.operation},
			Cause:    lock.Shown(server.endMissing.Error()),
			Observed: "the setup is complete on every selected server; the audit log of the server lacks the end entry of the operation",
			Next:     []exit.Action{{Action: "check the server; nothing is to be repeated", Command: "starshift " + commandServerCheck + " --servers " + name}},
		})
	}
	// The error that states the class of the command comes first.
	slices.SortStableFunc(errs, func(x, y *exit.StructuredError) int {
		switch {
		case x.Class == class && y.Class != class:
			return -1
		case y.Class == class && x.Class != class:
			return 1
		}
		return 0
	})

	s.note(ended)
	a.stands(s.standing(class))
	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, s.document(errs, class))
	} else {
		written = s.writeResult(ended)
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if len(errs) > 0 {
		// The exit class of the command stands, whether or not the result
		// could be written.
		return &reportedError{err: errs[0], class: class}
	}
	if written != nil {
		return fmt.Errorf("write the result of the command: %w", written)
	}
	return nil
}

// standing states what the setup has done, for the error of a result that
// cannot be written.
func (s *setupRun) standing(class exit.Class) standing {
	if !s.options.apply {
		return standing{}
	}
	done := standing{scope: exit.Scope{Operation: s.operation}}
	var names []string
	for _, server := range s.servers {
		outcome, _ := s.outcomeOf(server)
		names = append(names, server.server.Name+" "+string(outcome))
	}
	if class == exit.Success || class == exit.LiveWithFailures {
		done.complete = true
		done.observed = "the setup is complete on every selected server (" + strings.Join(names, ", ") + ")"
	} else {
		done.observed = fmt.Sprintf("the command had ended with the exit class %d before, which stays; outcomes of the servers: %s", class, strings.Join(names, ", "))
	}
	return done
}

// pendingText states what is pending or blocking on a server whose class
// is 7.
func (s *setupRun) pendingText(server *setupServer) string {
	name := server.server.Name
	if s.options.apply {
		var ids []string
		findings := server.findings()
		if server.after != nil && len(server.after.findings()) > 0 {
			findings = server.after.findings()
		}
		if !server.applied || server.after != nil {
			for _, f := range checks.Blockers(findings) {
				ids = append(ids, f.ID)
			}
		}
		if len(ids) == 0 {
			return name + ": the items could not be evaluated again"
		}
		return name + ": " + strings.Join(ids, ", ")
	}
	var parts []string
	if !server.steps.Empty() {
		parts = append(parts, stepsText(server.steps)+" pending")
	}
	if len(server.missing) > 0 {
		var ids []string
		for _, f := range server.missing {
			ids = append(ids, f.ID)
		}
		parts = append(parts, "missing without a step: "+strings.Join(ids, ", "))
	}
	return name + ": " + strings.Join(parts, "; ")
}

// problemsError returns the one error of a run that ends with exit class
// 7 on its servers.
func (s *setupRun) problemsError(pending []string) *exit.StructuredError {
	if s.options.apply {
		return &exit.StructuredError{
			Class:    exit.ProblemsFound,
			Code:     exit.FindingsBlocking,
			Message:  "a finding is still blocking after the steps of the setup",
			Cause:    "these checks failed, or their result could not be established: " + strings.Join(pending, "; "),
			Observed: "every step of the setup script ran on these servers, or none was pending",
			Next:     []exit.Action{{Action: "follow the remediation of each blocking finding, then check the servers again", Command: "starshift " + commandServerCheck}},
		}
	}
	return &exit.StructuredError{
		Class:    exit.ProblemsFound,
		Code:     exit.SetupStepsPending,
		Message:  "steps of the setup are pending, or something is missing for which the command provides no step",
		Cause:    strings.Join(pending, "; "),
		Observed: "the scripts were printed, and no server was changed",
		Next: []exit.Action{
			{Action: "run the printed script of each server as root on that server, or let starshift run it", Command: "starshift " + commandServerSetup + " --" + optionApply},
			{Action: "what no step supplies is named with its remedy by", Command: "starshift " + commandServerCheck},
		},
	}
}

// document returns the JSON document of the run.
func (s *setupRun) document(errs []*exit.StructuredError, class exit.Class) serverSetupDocument {
	a, r := s.a, s.r
	doc := serverSetupDocument{
		Document: a.newDocument(schemaServerSetup, a.line.command, errs),
		Apply:    s.options.apply,
		Servers:  make([]setupServerEntry, 0, len(s.servers)),
	}
	doc.Project = output.Optional(r.config.Project)
	doc.Environment = output.Optional(r.environment)
	doc.Operation = output.Optional(s.operation)
	for _, d := range r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
	for _, server := range s.servers {
		outcome, _ := s.outcomeOf(server)
		findings := server.findings()
		if server.after != nil && len(server.after.findings()) > 0 {
			findings = server.after.findings()
		}
		blocking, _ := counts(findings)
		entry := setupServerEntry{
			Name:     server.server.Name,
			Outcome:  outcome,
			Account:  output.Optional(server.server.User),
			Address:  server.server.Host,
			Steps:    []int{},
			Script:   output.Optional(server.text),
			Applied:  server.applied,
			Notes:    append([]string{}, server.notes...),
			Missing:  toFindingEntries(server.missing),
			Ready:    len(findings) > 0 && blocking == 0,
			Findings: toFindingEntries(findings),
		}
		for _, step := range server.steps.List() {
			entry.Steps = append(entry.Steps, int(step))
		}
		doc.Servers = append(doc.Servers, entry)
	}
	return doc
}

// stateOf returns the statement of one server: what is pending, what
// ran, or why nothing was done. ended is the error of a run whose work
// was ended before every server was settled, or nil.
func (s *setupRun) stateOf(server *setupServer, ended *exit.StructuredError) string {
	outcome, _ := s.outcomeOf(server)
	switch {
	case server.stopped && ended != nil:
		return fmt.Sprintf("not completed (%s)", ended.Code)
	case server.failure != nil:
		return fmt.Sprintf("%s (%s)", outcome, server.failure.Code)
	case server.refusal != nil:
		return fmt.Sprintf("not started (%s)", server.refusal.Code)
	case !server.done:
		return "not started"
	case server.applied:
		return stepsText(server.steps) + " ran"
	case s.options.apply && !server.steps.Empty():
		return stepsText(server.steps) + " pending; not run"
	case server.steps.Empty() && s.options.apply:
		return "nothing needs to change"
	case server.steps.Empty():
		return "no step is pending"
	}
	return stepsText(server.steps) + " pending"
}

// note writes the statements of the run that are no result: for each
// server what is pending or why nothing was done, what the command
// provides no installation step for, and what is missing without a step.
// They are notices on standard error, in both forms of the output.
func (s *setupRun) note(ended *exit.StructuredError) {
	a := s.a
	for _, server := range s.servers {
		_ = a.messages.Notice(fmt.Sprintf("%s: %s.", s.r.firstLineOf(server.server), s.stateOf(server, ended)))
		for _, note := range server.notes {
			_ = a.messages.Notice("  " + note + ".")
		}
		for _, f := range server.missing {
			text := fmt.Sprintf("  Missing without a step: %s: %s.", f.ID, lock.Shown(f.Observed))
			if f.Remediation != "" {
				text += " To do: " + lock.Shown(f.Remediation) + "."
			}
			_ = a.messages.Notice(text)
		}
	}
}

// writeResult writes the result of the run as text. Without --apply
// standard output receives the scripts and nothing else, in the order of
// the inventory. With --apply standard output receives the outcome of
// each server and its items after the steps. ended is the error of a run
// whose work was ended before every server was settled, or nil.
func (s *setupRun) writeResult(ended *exit.StructuredError) error {
	out := &printer{w: s.a.inv.Stdout}
	for _, server := range s.servers {
		if !s.options.apply {
			if server.text != "" {
				out.printf("%s", server.text)
			}
			continue
		}
		out.printf("%s: %s\n", s.r.firstLineOf(server.server), s.stateOf(server, ended))
		findings, groups := server.findings(), server.groups
		if server.after != nil && len(server.after.findings()) > 0 {
			findings, groups = server.after.findings(), server.after.groups
		}
		if len(findings) == 0 {
			continue
		}
		writeGroups(out, groups)
		blocking, warnings := counts(findings)
		verdict := "ready"
		if blocking > 0 {
			verdict = "not ready"
		}
		out.printf("  %s: %s, %s\n", verdict, counted(blocking, "blocking finding"), counted(warnings, "warning"))
	}
	return out.err
}
