package cli

import (
	"fmt"
	"io"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/transport"
)

// commandDoctor is the command that diagnoses the operator machine and
// the configuration.
const commandDoctor = "doctor"

// schemaDoctor identifies the document of the command doctor.
const schemaDoctor output.Schema = "doctor/v1"

// checkedLocally is the observed state of the error of the command, which
// changes nothing.
const checkedLocally = "the operator machine and the configuration were checked; no server was contacted, and nothing was changed"

func doctorCommand() command {
	return command{
		name:     commandDoctor,
		group:    groupDiagnosis,
		purpose:  "Diagnose the operator machine and the configuration",
		synopsis: "starshift doctor [--environment <name>] [--config <file>] [--output text|json]",
		description: "Runs a fixed set of checks on the operator machine and reports each as\n" +
			"a finding with its identifier, its result, what was observed, what the\n" +
			"check needs and what to do. The checks look at the configuration file\n" +
			"and its validity, by the rules of config validate, at its references,\n" +
			"at minimum_tool_version and at its routes; at the files that hook\n" +
			"entries name and at the sources of the secrets; at the shell /bin/sh,\n" +
			"which is needed only where a hook entry runs on the operator machine\n" +
			"or a secret has a command source; at the OpenSSH client and its\n" +
			"version; at the host keys that the project records for the servers;\n" +
			"at Docker with Buildx, at the builder and at Git, which are needed\n" +
			"only where the configuration builds an image; at the directory of the\n" +
			"local log files; and at the environment variables with the prefix\n" +
			"STARSHIFT_. A check that depends on one that did not pass is\n" +
			"skipped and names it, and the check of the builder is skipped for a\n" +
			"configuration that builds no image. The results are pass, warn, fail,\n" +
			"skipped and unknown; a failed check and a check without a result are\n" +
			"blocking findings. The output ends with a count per result. The command\n" +
			"changes no server and asks for no confirmation. It contacts no server,\n" +
			"resolves no secret, reads no value of a secret source, runs no hook and\n" +
			"no command of the configuration, and writes no file. It starts two\n" +
			"programs. The OpenSSH client prints its version. The docker program is\n" +
			"started only where the configuration builds an image or delivers one\n" +
			"through the local registry, with queries that only read: it states its\n" +
			"version and that of Buildx, the Docker Engine with its image store, and\n" +
			"the builders of Buildx. It asks the Docker Engine and the builders that\n" +
			"the Docker configuration of the account names, also where one of them\n" +
			"runs on another machine. Nothing is pulled, built, created or removed;\n" +
			"Buildx notes the builder in use in its own folder, as on every use.",
		examples: []string{
			"starshift doctor",
			"starshift doctor --environment production",
			"starshift doctor --config deploy/app.yaml --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "No finding is blocking"},
			{class: exit.Usage, when: "The command line is not valid, or the selection of the environment gives none"},
			{class: exit.ProblemsFound, when: "One or more findings are blocking, a configuration that cannot be found or is not valid included"},
		}, signalClasses("the command")...),
		documents: []output.Declaration{{
			Schema:      schemaDoctor,
			Description: "The result of the command doctor: one finding for each check, with its identifier, its result, its severity, what it concerns, what was observed, what the check needs and what to do.",
			Type:        reflect.TypeFor[doctorDocument](),
		}},
		run: runDoctor,
	}
}

// findingID is the identifier of a check, in the form <area>.<condition>.
// The identifiers form an open enumeration: checks are added in any
// release.
type findingID string

// The identifiers of the checks that need no server
// (docs/spec/14-operations.md, OPR-024), in the order of the output.
const (
	findingConfigFound       findingID = "local.config_found"
	findingConfigValid       findingID = "local.config_valid"
	findingConfigReferences  findingID = "local.config_references"
	findingToolVersion       findingID = "local.tool_version"
	findingRouteConflicts    findingID = "local.route_conflicts"
	findingHookFiles         findingID = "local.hook_files"
	findingSecretSources     findingID = "local.secret_sources"
	findingShell             findingID = "local.shell"
	findingClientMissing               = findingID(exit.SSHClientMissing)
	findingClientUnsupported           = findingID(exit.SSHClientUnsupported)
	findingKnownServers      findingID = "local.known_servers"
	findingDockerClient      findingID = "local.docker_client"
	findingBuilder           findingID = "local.builder"
	findingGit               findingID = "local.git"
	findingLogDirectory      findingID = "local.log_directory"
	findingVariables         findingID = "local.environment_variables"
)

// findingResult is the result of a check. The results form a closed
// enumeration.
type findingResult string

// The results of a check.
const (
	// findingPass: the check found what it needs. Its finding may carry
	// facts.
	findingPass findingResult = "pass"
	// findingWarn: the check found a problem of the severity warning.
	findingWarn findingResult = "warn"
	// findingFail: the check found a problem of the severity blocking.
	findingFail findingResult = "fail"
	// findingSkipped: a check that this one depends on did not pass.
	findingSkipped findingResult = "skipped"
	// findingUnknown: no result could be established. It counts as a
	// blocking finding.
	findingUnknown findingResult = "unknown"
)

// findingResults returns every result of a check, in the order of the
// count that ends the text form.
func findingResults() []findingResult {
	return []findingResult{findingPass, findingWarn, findingFail, findingSkipped, findingUnknown}
}

// findingSeverity is the severity of a finding. The severities form a
// closed enumeration.
type findingSeverity string

// The severities of a finding.
const (
	severityInfo     findingSeverity = "info"
	severityWarning  findingSeverity = "warning"
	severityBlocking findingSeverity = "blocking"
)

// findingSeverities returns every severity of a finding.
func findingSeverities() []findingSeverity {
	return []findingSeverity{severityInfo, severityWarning, severityBlocking}
}

// severityOf returns the severity that goes with a result: a failed check
// and a check without a result are blocking, a warning is a warning, and
// what a passed or a skipped check states is information.
func severityOf(result findingResult) findingSeverity {
	switch result {
	case findingFail, findingUnknown:
		return severityBlocking
	case findingWarn:
		return severityWarning
	case findingPass, findingSkipped:
	}
	return severityInfo
}

// finding is the result of one check.
type finding struct {
	id     findingID
	result findingResult
	// observed states what was found, and expected what the check needs.
	// observed may have several lines.
	observed string
	expected string
	// remediation states what to do. It is empty where nothing is to be
	// done.
	remediation string
}

// blocking reports whether the finding is a blocking one.
func (f finding) blocking() bool {
	return severityOf(f.result) == severityBlocking
}

// findingScope names what a finding concerns in a document. A member is
// null for a finding that concerns no single server or service.
type findingScope struct {
	Server  *string `json:"server"`
	Service *string `json:"service"`
}

// findingEntry is one finding in a document.
type findingEntry struct {
	ID       findingID       `json:"id"`
	Result   findingResult   `json:"result"`
	Severity findingSeverity `json:"severity"`
	Scope    findingScope    `json:"scope"`
	// Observed states what was found, and Expected what the check needs.
	Observed string `json:"observed"`
	Expected string `json:"expected"`
	// Remediation states what to do, or is null where nothing is to be
	// done.
	Remediation *string `json:"remediation"`
}

// doctorDocument is the JSON document of the command doctor.
type doctorDocument struct {
	output.Document
	Findings []findingEntry `json:"findings"`
}

// diagnosis is one run of doctor.
type diagnosis struct {
	a *app
	// environment holds the variables that the lookup of programs reads.
	environment transport.Environment
	// docker starts the docker program of the operator machine, for the
	// queries of the checks of Docker and of the builder.
	docker *localdocker.Client
	// inspection is what the static validation found about the
	// configuration.
	inspection *static.Inspection
	// project is what the checks read of a configuration that is loaded.
	// It is nil for every other configuration.
	project *diagnosedProject
}

func runDoctor(a *app, cmd *cobra.Command) error {
	ctx := cmd.Context()
	// The static validation is the one of every other command. It is the
	// only step whose error ends the command: a selection that gives no
	// environment is a usage error.
	inspection, err := static.Inspect(ctx, a.call())
	if err != nil {
		return err
	}
	d := &diagnosis{
		a:           a,
		environment: transport.NewEnvironment(a.inv.Getenv),
		docker:      localdocker.New(localdocker.NewEnvironment(a.inv.Getenv), a.inv.queryLimit),
		inspection:  inspection,
	}
	if inspection.Loaded != nil {
		if d.project, err = diagnose(inspection.Loaded); err != nil {
			return err
		}
	}
	findings, err := d.local(ctx)
	if err != nil {
		return err
	}
	return d.end(findings)
}

// end reports the result of the run: on standard output the findings
// and the count per result or, with JSON output, the document of the
// command, and on standard error the one error of a run with a blocking
// finding. The exit class is 7 with a blocking finding and 0 without.
func (d *diagnosis) end(findings []finding) error {
	a := d.a
	var errs []*exit.StructuredError
	if failure := blockingFindings(findings); failure != nil {
		errs = append(errs, failure)
	}

	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, d.document(findings, errs))
	} else {
		written = writeFindings(a.inv.Stdout, findings)
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if len(errs) > 0 {
		// The exit class of the command stands, whether or not the result
		// could be written.
		return &reportedError{err: errs[0]}
	}
	if written != nil {
		return fmt.Errorf("write the result of the command: %w", written)
	}
	return nil
}

// blockingFindings returns the error of a run with one or more blocking
// findings, or nil. The findings are the result of the command; the
// error carries the exit class and names the checks.
func blockingFindings(findings []finding) *exit.StructuredError {
	var names []string
	for _, f := range findings {
		if f.blocking() {
			names = append(names, string(f.id))
		}
	}
	if len(names) == 0 {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.ProblemsFound,
		Code:     exit.FindingsBlocking,
		Message:  fmt.Sprintf("the checks found %s", counted(len(names), "blocking finding")),
		Cause:    "these checks failed, or their result could not be established: " + strings.Join(names, ", "),
		Observed: checkedLocally,
		Next:     []exit.Action{{Action: "follow the remediation of each blocking finding, then run the checks again", Command: "starshift " + commandDoctor}},
	}
}

// document returns the JSON document of the run.
func (d *diagnosis) document(findings []finding, errs []*exit.StructuredError) doctorDocument {
	doc := doctorDocument{
		Document: d.a.newDocument(schemaDoctor, d.a.line.command, errs),
		Findings: make([]findingEntry, 0, len(findings)),
	}
	doc.Environment = output.Optional(d.inspection.Environment)
	if loaded := d.inspection.Loaded; loaded != nil {
		doc.Project = output.Optional(loaded.Config.Project)
		for _, warning := range loaded.Warnings {
			doc.Warnings = append(doc.Warnings, output.WarningEntry{
				Code:    output.WarningCode(warning.Code),
				Message: warning.String(),
				Scope:   output.ScopeOf(exit.Scope{}),
			})
		}
	}
	for _, f := range findings {
		doc.Findings = append(doc.Findings, findingEntry{
			ID:          f.id,
			Result:      f.result,
			Severity:    severityOf(f.result),
			Observed:    f.observed,
			Expected:    f.expected,
			Remediation: output.Optional(f.remediation),
		})
	}
	return doc
}

// The labels of the lines of a finding in the text form, and the indent
// of the lines that follow the first line of a text.
const (
	labelObserved    = "observed:     "
	labelExpected    = "expected:     "
	labelRemediation = "remediation:  "
	findingIndent    = "      "
)

// writeFindings writes the result of the run as text: the group of the
// local checks with one block for each finding, and the count per
// result. A finding states its result, its identifier and what was
// observed, and a finding that did not pass also what the check needs
// and what to do.
func writeFindings(w io.Writer, findings []finding) error {
	p := &printer{w: w}
	p.printf("Local checks:\n")
	width := 0
	for _, result := range findingResults() {
		width = max(width, len(result))
	}
	counts := map[findingResult]int{}
	for _, f := range findings {
		counts[f.result]++
		p.printf("  %-*s  %s\n", width, f.result, f.id)
		writeFindingText(p, labelObserved, f.observed)
		if f.result != findingPass {
			writeFindingText(p, labelExpected, f.expected)
		}
		if f.remediation != "" {
			writeFindingText(p, labelRemediation, f.remediation)
		}
	}
	parts := make([]string, 0, len(findingResults()))
	for _, result := range findingResults() {
		parts = append(parts, fmt.Sprintf("%d %s", counts[result], result))
	}
	p.printf("Results: %s.\n", strings.Join(parts, ", "))
	return p.err
}

// writeFindingText writes one text of a finding under its label. The
// lines after the first are indented below the text.
func writeFindingText(p *printer, label, text string) {
	first, rest, _ := strings.Cut(text, "\n")
	p.printf("%s%s%s\n", findingIndent, label, first)
	if rest == "" {
		return
	}
	indent := findingIndent + strings.Repeat(" ", len(label))
	for line := range strings.SplitSeq(rest, "\n") {
		p.printf("%s%s\n", indent, line)
	}
}
