package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/transport"
)

// maxFindingLines is the largest number of diagnostics of the
// configuration that a finding quotes. The command config validate
// reports all.
const maxFindingLines = 20

// variablePrefix begins the name of every environment variable of
// starshift.
const variablePrefix = "STARSHIFT_"

// defaultPort is the port of the SSH service of a server that names
// none.
const defaultPort = 22

// What each check needs, as its finding states it.
const (
	expectedConfigFound  = "exactly one configuration file at the expected or given path"
	expectedConfigValid  = "a configuration that parses, renders and validates by the rules of starshift config validate"
	expectedReferences   = "every reference to a server, service, task, secret or volume names something declared"
	expectedToolVersion  = "a version of starshift that satisfies minimum_tool_version"
	expectedRoutes       = "no two routes with the same host name and path prefix"
	expectedHookFiles    = "every hook entry whose run is one word with a slash names an existing, executable file"
	expectedSources      = "every file source exists and is readable, and every environment source names a variable that is set"
	expectedClient       = "the program ssh in an absolute entry of PATH"
	expectedKnownServers = "a host key in .starshift/known_hosts for every server of the inventory"
	expectedDocker       = "Docker with Buildx, where the configuration builds an image or delivers through the local registry"
	expectedBuilder      = "the builder that build.builder names exists, and a build for several platforms has the containerd image store"
	expectedGit          = "Git and a Git working tree, where the source of a build or the version is taken from Git"
	expectedLogDirectory = "a directory for the local log files that can be written to"
	expectedVariables    = "no variable with the prefix STARSHIFT_ that starshift does not recognise"
)

// expectedClientVersion states the version of the OpenSSH client that
// the check needs.
func expectedClientVersion() string {
	return fmt.Sprintf("the OpenSSH client, version %s or later", transport.MinimumVersion())
}

// local runs the checks that need no server, in the order of the
// requirement, and returns one finding for each identifier. It contacts
// no server, resolves no secret and runs no command of the
// configuration. An error means that the checks were ended.
func (d *diagnosis) local(ctx context.Context) ([]finding, error) {
	findings := []finding{d.configFound(), d.configValid()}
	findings = append(findings,
		d.ofValidation(findingConfigReferences, expectedReferences, config.TopicReference,
			"correct the references that the diagnostics name, then run the checks again"),
		d.toolVersion(),
		d.ofValidation(findingRouteConflicts, expectedRoutes, config.TopicRouteConflict,
			"give the routes different host names or path prefixes, then run the checks again"),
		d.hookFiles(),
		d.secretSources(),
	)
	client, err := d.client(ctx)
	if err != nil {
		return nil, err
	}
	findings = append(findings, client...)
	docker := d.dockerClient()
	findings = append(findings, d.knownServers(), docker, d.builder(docker), d.git(), d.logDirectory(), d.variables())
	return findings, nil
}

// skipped returns the finding of a check that was not made, because the
// check that it depends on did not pass.
func skipped(id findingID, expected string, dependsOn findingID) finding {
	return finding{
		id:       id,
		result:   findingSkipped,
		observed: fmt.Sprintf("the check was not made: it depends on %s, which did not pass", dependsOn),
		expected: expected,
	}
}

// withoutConfiguration returns the finding of a check that needs the
// loaded configuration, for a configuration that is not loaded: the check
// is skipped and names the check of the configuration that did not pass.
// It reports false for a configuration that is loaded.
func (d *diagnosis) withoutConfiguration(id findingID, expected string) (finding, bool) {
	switch {
	case d.project != nil:
		return finding{}, false
	case d.inspection.Unusable != nil && !d.inspection.Found:
		return skipped(id, expected, findingConfigFound), true
	}
	return skipped(id, expected, findingConfigValid), true
}

// quoted returns a text that quotes the configuration as a finding
// states it: without a value that the configuration read from an
// environment variable.
func (d *diagnosis) quoted(text string) string {
	if d.project == nil {
		return text
	}
	return d.project.loaded.Redact(text)
}

// configFound reports whether exactly one configuration file is found at
// the expected or given path.
func (d *diagnosis) configFound() finding {
	f := finding{id: findingConfigFound, result: findingPass, expected: expectedConfigFound}
	switch failure := d.inspection.Unusable; {
	case failure != nil && !d.inspection.Found:
		f.result = findingFail
		f.observed = failure.Message + ": " + failure.Cause
		f.remediation = failure.Next[0].Action
	case failure != nil:
		f.observed = "the configuration file was found"
	default:
		f.observed = "the configuration file " + d.inspection.Source.Name
	}
	return f
}

// configValid reports whether the configuration parses, renders and
// validates, with the diagnostics of the static validation: each with
// its file, line and column.
func (d *diagnosis) configValid() finding {
	in := d.inspection
	f := finding{id: findingConfigValid, result: findingPass, expected: expectedConfigValid}
	errs, warnings := 0, 0
	for _, diagnostic := range in.Diagnostics {
		if diagnostic.Severity == config.SeverityError {
			errs++
		} else {
			warnings++
		}
	}
	switch {
	case in.Unusable != nil && !in.Found:
		return skipped(findingConfigValid, expectedConfigValid, findingConfigFound)
	case in.Unusable != nil:
		f.result = findingFail
		f.observed = in.Unusable.Message + ": " + in.Unusable.Cause
		f.remediation = in.Unusable.Next[0].Action
	case in.Loaded == nil:
		f.result = findingFail
		validated := "the static validation"
		if in.Environment != "" {
			validated += " of the environment " + in.Environment
		}
		f.observed = fmt.Sprintf("%s found %s, %s", validated, counted(errs, "error"), counted(warnings, "warning")) + quotedDiagnostics(in.Diagnostics)
		f.remediation = "correct what the diagnostics name, then check the file again with starshift config validate"
	default:
		f.observed = fmt.Sprintf("%s is valid for the environment %s of the project %s", in.Source.Name, in.Environment, in.Loaded.Config.Project)
		if warnings > 0 {
			f.observed += fmt.Sprintf("; the static validation reports %s", counted(warnings, "warning")) + quotedDiagnostics(in.Diagnostics)
		}
	}
	return f
}

// quotedDiagnostics returns diagnostics of the configuration as the lines
// that follow the first line of a finding: one line for each, at most
// maxFindingLines of them, then the number of the others.
func quotedDiagnostics(diagnostics config.Diagnostics) string {
	var b strings.Builder
	for i, diagnostic := range diagnostics {
		if i == maxFindingLines {
			fmt.Fprintf(&b, "\n%s more; starshift config validate reports all", counted(len(diagnostics)-maxFindingLines, "diagnostic"))
			break
		}
		b.WriteString("\n" + diagnostic.String())
	}
	return b.String()
}

// ofValidation returns the finding of a check whose rules are part of
// the static validation: it fails with the errors of its topic, passes
// for a valid configuration, and is skipped where the configuration is
// not valid for another reason, because the validation then did not
// reach every rule of the topic.
func (d *diagnosis) ofValidation(id findingID, expected string, topic config.Topic, remediation string) finding {
	in := d.inspection
	var found config.Diagnostics
	for _, diagnostic := range in.Diagnostics {
		if diagnostic.Concerns(topic) {
			found = append(found, diagnostic)
		}
	}
	switch {
	case len(found) > 0:
		return finding{
			id:          id,
			result:      findingFail,
			observed:    "the static validation found " + counted(len(found), "error") + quotedDiagnostics(found),
			expected:    expected,
			remediation: remediation,
		}
	case in.Loaded != nil:
		return finding{id: id, result: findingPass, observed: "the static validation found no such error", expected: expected}
	}
	skip, _ := d.withoutConfiguration(id, expected)
	return skip
}

// toolVersion reports whether the running version satisfies
// minimum_tool_version.
func (d *diagnosis) toolVersion() finding {
	f := d.ofValidation(findingToolVersion, expectedToolVersion, config.TopicToolVersion,
		"install a version of starshift that satisfies minimum_tool_version, as the diagnostic states")
	if f.result != findingPass {
		return f
	}
	f.observed = "version " + d.a.inv.Build.Version + " of starshift"
	if minimum := wordAt(d.project.loaded.Config.Document, "minimum_tool_version"); minimum != "" {
		f.observed += "; minimum_tool_version is " + minimum
	} else {
		f.observed += "; the configuration states no minimum_tool_version"
	}
	// A version that cannot be compared is a warning of the validation.
	for _, diagnostic := range d.inspection.Diagnostics {
		if diagnostic.Path == "minimum_tool_version" {
			f.observed += "\n" + diagnostic.String()
		}
	}
	return f
}

// hookFiles reports the local hook entries whose command string is the
// path of a file that does not exist or cannot be executed. Validation
// checks no part of a command string as a path, so such an entry is a
// warning here only, and it fails when it is run.
func (d *diagnosis) hookFiles() finding {
	if skip, without := d.withoutConfiguration(findingHookFiles, expectedHookFiles); without {
		return skip
	}
	f := finding{id: findingHookFiles, result: findingPass, expected: expectedHookFiles}
	entries := 0
	for _, list := range d.project.hooks {
		entries += len(list)
	}
	var lines []string
	for _, problem := range hook.InspectFiles(d.project.root, d.project.hooks) {
		lines = append(lines, fmt.Sprintf("%s at %s: the file %s %s; the entry fails when it is run", problem.Entry, problem.Point, problem.Path, problem.Problem))
	}
	if len(lines) == 0 {
		switch entries {
		case 0:
			f.observed = "no hook entry is declared"
		case 1:
			f.observed = "1 hook entry is declared; it names no file that is missing or not executable"
		default:
			f.observed = fmt.Sprintf("%d hook entries are declared; none names a file that is missing or not executable", entries)
		}
		return f
	}
	f.result = findingWarn
	f.observed = d.quoted(strings.Join(lines, "\n"))
	f.remediation = "create each file and make it executable, or correct run of the entry"
	return f
}

// secretSources reports the sources of secrets that cannot supply a
// value, as a look without their content finds them. No value is read
// and no command of a secret is run.
func (d *diagnosis) secretSources() finding {
	if skip, without := d.withoutConfiguration(findingSecretSources, expectedSources); without {
		return skip
	}
	f := finding{id: findingSecretSources, result: findingPass, expected: expectedSources}
	commands := 0
	for _, definition := range d.project.secrets {
		if definition.Kind == secret.SourceCommand {
			commands++
		}
	}
	resolver := secret.NewResolver(secret.Options{
		Definitions: d.project.secrets,
		Root:        d.project.root,
		Home:        d.environment.Home,
		Lookup:      d.a.lookupEnv,
	})
	problems := resolver.InspectSources()
	notRun := ""
	if commands > 0 {
		notRun = "; not run: " + counted(commands, "command source")
	}
	switch {
	case len(d.project.secrets) == 0:
		f.observed = "no secret is declared"
		return f
	case len(problems) == 0:
		f.observed = "declared: " + counted(len(d.project.secrets), "secret") + "; every file source and every environment source can supply a value" + notRun
		return f
	}
	var lines, next []string
	for _, problem := range problems {
		lines = append(lines, fmt.Sprintf("%s: %s", problem.Name, problem.Reason))
		if !slices.Contains(next, problem.Next) {
			next = append(next, problem.Next)
		}
	}
	f.result = findingWarn
	f.observed = d.quoted(strings.Join(lines, "\n") + notRun)
	f.remediation = d.quoted(strings.Join(next, "; "))
	return f
}

// client reports whether the OpenSSH client is installed and whether its
// version is supported: the two findings of the prerequisite of every
// command that contacts a server. The version is read by the transport,
// which starts the client with the one argument that prints it. An error
// means that the check was ended.
func (d *diagnosis) client(ctx context.Context) ([]finding, error) {
	missing := finding{id: findingClientMissing, result: findingPass, expected: expectedClient}
	unsupported := finding{id: findingClientUnsupported, result: findingPass, expected: expectedClientVersion()}
	client, err := transport.FindClient(ctx, d.environment)
	var declared *exit.StructuredError
	switch {
	case err == nil:
		missing.observed = "the program " + client.Path
		unsupported.observed = "OpenSSH " + client.Version.String()
	case ctx.Err() != nil:
		return nil, fmt.Errorf("read the version of the OpenSSH client: %w", err)
	case errors.As(err, &declared) && declared.Code == exit.SSHClientMissing:
		missing.result = findingFail
		missing.observed = declared.Cause
		missing.remediation = declared.Next[0].Action
		unsupported = skipped(findingClientUnsupported, expectedClientVersion(), findingClientMissing)
	case errors.As(err, &declared) && declared.Code == exit.SSHClientUnsupported:
		if path, found := d.environment.FindProgram("ssh"); found {
			missing.observed = "the program " + path
		}
		unsupported.result = findingFail
		unsupported.observed = declared.Cause
		unsupported.remediation = declared.Next[0].Action
	default:
		missing.result, unsupported.result = findingUnknown, findingUnknown
		missing.observed = "the program could not be looked for: " + err.Error()
		unsupported.observed = missing.observed
	}
	return []finding{missing, unsupported}, nil
}

// lookupName returns the name under which the OpenSSH client looks the
// host key of a server up: the address, or "[address]:port" for a port
// other than 22.
func lookupName(server inventory.Server) string {
	if server.Port == 0 || server.Port == defaultPort {
		return server.Host
	}
	return "[" + server.Host + "]:" + strconv.Itoa(server.Port)
}

// knownServers reports the servers of the inventory for which the
// project file holds no host key. The lookup name of a server is the one
// of its entry in the inventory. A server behind jump servers is looked
// up by another name, which this version does not form: it is named and
// not checked.
func (d *diagnosis) knownServers() finding {
	if skip, without := d.withoutConfiguration(findingKnownServers, expectedKnownServers); without {
		return skip
	}
	f := finding{id: findingKnownServers, result: findingPass, expected: expectedKnownServers}
	var checked []inventory.Server
	var names, behindJumps []string
	for _, server := range d.project.inventory.Servers {
		if len(server.Jump) > 0 {
			behindJumps = append(behindJumps, server.Name)
			continue
		}
		checked = append(checked, server)
		names = append(names, lookupName(server))
	}
	notChecked := ""
	if len(behindJumps) > 0 {
		notChecked = "; not checked, because this version does not support jump servers: " + strings.Join(behindJumps, ", ")
	}
	project, err := transport.NewProjectTrust(d.project.root)
	var held []bool
	if err == nil {
		held, err = project.Holds(names)
	}
	if err != nil {
		f.result = findingWarn
		f.observed = "the file .starshift/known_hosts of the project could not be read: " + causeOf(err)
		f.remediation = "make the file a regular file that can be read, then run the checks again"
		return f
	}
	var unknown, shown []string
	for i, server := range checked {
		if !held[i] {
			unknown = append(unknown, server.Name)
			shown = append(shown, fmt.Sprintf("%s (%s)", server.Name, names[i]))
		}
	}
	if len(unknown) == 0 {
		f.observed = d.quoted("a host key is recorded for every server that was checked: " + counted(len(checked), "server") + notChecked)
		return f
	}
	f.result = findingWarn
	f.observed = d.quoted("no host key is recorded for: " + strings.Join(shown, ", ") + notChecked)
	f.remediation = "compare the fingerprints of the host keys with values obtained through a trusted channel and record the keys with starshift server trust --servers " +
		strings.Join(unknown, ",")
	return f
}

// causeOf returns the cause of an error for a finding: that of a
// structured error, otherwise the text of the error.
func causeOf(err error) string {
	var declared *exit.StructuredError
	if errors.As(err, &declared) {
		return declared.Message + ": " + declared.Cause
	}
	return err.Error()
}

// dockerClient reports whether the program of Docker is installed, which
// is a blocking finding only where the configuration builds an image or
// delivers one through the local registry. The program is looked for
// and not started: its version, Buildx and the Docker Engine are checked
// by the operation that builds.
func (d *diagnosis) dockerClient() finding {
	if skip, without := d.withoutConfiguration(findingDockerClient, expectedDocker); without {
		return skip
	}
	f := finding{id: findingDockerClient, result: findingPass, expected: expectedDocker}
	needs := d.project.needs
	reason := ""
	switch {
	case needs.builds:
		reason = "the configuration builds the image of the service " + needs.built
	case needs.transfer:
		reason = fmt.Sprintf("the image %s has no registry address and is delivered through the local registry", needs.transferred)
	}
	path, found := d.environment.FindProgram(programDocker)
	switch {
	case found:
		f.observed = "the program " + path + "; it was not started, so its version, Buildx and the Docker Engine are not checked here: the operation that builds checks them"
	case reason == "":
		f.observed = "the program " + programDocker + " was not found in an absolute entry of PATH; the configuration builds no image and delivers none through the local registry, so it is not needed"
	default:
		f.result = findingFail
		f.observed = d.quoted("the program " + programDocker + " was not found in an absolute entry of PATH; " + reason)
		f.remediation = "install Docker with Buildx, or add its folder to PATH"
	}
	return f
}

// builder reports on the builder and on the image store of a build. A
// configuration that names no builder and builds for one platform needs
// neither. For every other build the result cannot be established
// without the programs of Docker, which the command does not start: the
// finding states what is to be inspected.
func (d *diagnosis) builder(docker finding) finding {
	if skip, without := d.withoutConfiguration(findingBuilder, expectedBuilder); without {
		return skip
	}
	f := finding{id: findingBuilder, result: findingPass, expected: expectedBuilder}
	needs := d.project.needs
	var open []string
	if needs.builder != "" {
		open = append(open, "build.builder names the builder "+needs.builder)
	}
	if len(needs.platforms) > 1 {
		open = append(open, "the build is for the platforms "+strings.Join(needs.platforms, " and ")+", which needs the containerd image store")
	}
	switch {
	case !needs.builds:
		f.observed = "the configuration builds no image"
	case len(open) == 0:
		f.observed = "the configuration names no builder and builds for one platform"
		if len(needs.platforms) == 1 {
			f.observed += ", " + needs.platforms[0]
		}
	case docker.result != findingPass:
		return skipped(findingBuilder, expectedBuilder, findingDockerClient)
	default:
		f.result = findingUnknown
		f.observed = d.quoted(strings.Join(open, "; ") + "; this version of starshift does not inspect builders and the image store")
		f.remediation = "inspect the builder and the image store with the command line of Docker before an image is built"
	}
	return f
}

// git reports whether Git is installed and whether the project lies in
// a Git working tree, which is a blocking finding only where the source
// of a build or the version is taken from Git: for a build from the
// commit always, also with a supplied version, and for a build from the
// working tree where the project lies in a Git working tree. The program
// is looked for and not started.
func (d *diagnosis) git() finding {
	if skip, without := d.withoutConfiguration(findingGit, expectedGit); without {
		return skip
	}
	f := finding{id: findingGit, result: findingPass, expected: expectedGit}
	needs := d.project.needs
	path, installed := d.environment.FindProgram(programGit)
	tree, inTree := workTree(d.project.root)
	program := "the program " + programGit + " was not found in an absolute entry of PATH"
	if installed {
		program = "the program " + path
	}
	place := "the project lies in no Git working tree: no directory from " + d.project.root + " upwards holds " + gitFolder
	if inTree {
		place = "the project lies in the Git working tree " + tree
	}
	f.observed = program + "; " + place
	why := "; the build takes its source from the commit that is checked out (build.source: commit)"
	if needs.source != sourceCommit {
		why = "; a build from the working tree checks it for changes that are not committed"
	}
	switch {
	case !needs.builds:
		f.observed += "; the configuration builds no image, so Git is not needed"
	case needs.source != sourceCommit && !inTree:
		f.observed += "; the build takes the working tree as it is, so Git is not needed, and a version must be supplied"
	case installed && inTree:
		f.observed += why
	default:
		f.result = findingFail
		f.observed += why
		var next []string
		if !installed {
			next = append(next, "install Git, or add its folder to PATH")
		}
		if !inTree {
			next = append(next, "place the project in a Git repository, or set build.source to working_tree and supply a version")
		}
		f.remediation = strings.Join(next, "; ")
	}
	return f
}

// logDirectory reports whether a local log file can be written. The
// directory is looked at and not created.
func (d *diagnosis) logDirectory() finding {
	f := finding{id: findingLogDirectory, result: findingPass, expected: expectedLogDirectory}
	env := output.ReadLogEnvironment(d.a.inv.Getenv)
	if !env.Enabled() {
		f.observed = "the local log files are turned off with STARSHIFT_LOG_FILES"
		return f
	}
	state := env.InspectDirectory()
	switch {
	case state.Problem != "":
		f.result = findingWarn
		f.observed = state.Problem
		f.remediation = "give the folders of starshift the mode 0700 and make the directory writable, or name another directory with STARSHIFT_LOG_DIR"
	case state.Exists:
		f.observed = "the directory " + state.Path
	default:
		f.observed = "the directory " + state.Path + " does not exist and can be created"
	}
	return f
}

// variables reports the environment variables with the prefix of
// starshift that it does not recognise. Such a variable has no effect,
// so the finding is information. Only names are read and shown.
func (d *diagnosis) variables() finding {
	f := finding{id: findingVariables, result: findingPass, expected: expectedVariables}
	var recognised, unknown []string
	for _, v := range variables() {
		recognised = append(recognised, v.name)
	}
	if d.a.inv.Environ != nil {
		for _, entry := range d.a.inv.Environ() {
			name, value, _ := strings.Cut(entry, "=")
			// A variable that is set to the empty string counts as not set.
			if value != "" && strings.HasPrefix(name, variablePrefix) && !slices.Contains(recognised, name) && !slices.Contains(unknown, name) {
				unknown = append(unknown, name)
			}
		}
	}
	slices.Sort(unknown)
	if len(unknown) == 0 {
		f.observed = "no such variable is set"
		return f
	}
	f.observed = "set and not recognised, so without effect: " + strings.Join(unknown, ", ")
	f.remediation = "unset the variables, or correct their names"
	return f
}
