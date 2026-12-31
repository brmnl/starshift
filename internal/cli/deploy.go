package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/transport"
)

// commandDeploy is the command that deploys a version.
const commandDeploy = "deploy"

// The options of the command deploy
// (docs/spec/04-deployment-and-releases.md, REL-011).
const (
	optionVersion           = "version"
	optionRecreate          = "recreate"
	optionDryRun            = "dry-run"
	optionOffline           = "offline"
	optionSkipHook          = "skip-hook"
	optionSkipCapacityCheck = "skip-capacity-check"
	optionUpdateStateful    = "update-stateful"
	optionAllowMajorVersion = "allow-major-version"
	optionAllowIPv6Hazard   = "allow-ipv6-route-hazard"
	optionWorkingTree       = "working-tree"
	optionAllowDirty        = "allow-dirty"
	optionNoCache           = "no-cache"
	optionPull              = "pull"
)

// tickInterval is the time between two redraws of the progress of a
// command that works (docs/spec/15-cli-and-output.md, CLI-017, CLI-018).
const tickInterval = time.Second

func deployCommand() command {
	return command{
		name:     commandDeploy,
		group:    groupEveryday,
		purpose:  "Deploy a version",
		synopsis: "starshift deploy --version <version> [--servers <selection>] [--services <selection>] [--recreate] [--yes] [--lock-wait <duration>] [--dry-run --offline] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Deploys one version of the project to the targeted servers of the\n" +
			"selected environment. The command resolves the image of every service\n" +
			"to its digest, through the Docker Engine of one targeted server, takes\n" +
			"the lock of the project and environment on every targeted server,\n" +
			"checks each server, observes what it holds and prints the plan: one\n" +
			"action for each application service on each server. It then makes sure\n" +
			"that every server holds every image, resolves the secrets, writes the\n" +
			"release record, creates the network of the project where it is missing,\n" +
			"and replaces the services in the batches of the plan. A service is\n" +
			"replaced with overlap unless its replacement mode is stop-first: the\n" +
			"new container is ready before the former one is retired, and a new\n" +
			"container that does not become ready leaves the former one serving.\n" +
			"Deploying a version that is deployed changes nothing and ends with\n" +
			"exit class 0. Running the command again after an interruption\n" +
			"continues the release from what the servers hold. A plan that removes\n" +
			"a service needs a confirmation, which --yes gives.\n" +
			"\n" +
			"This version deploys an existing version: --version is needed, and\n" +
			"nothing is built. It deploys application services without a route whose\n" +
			"image a registry holds. A service that needs a part which this version\n" +
			"does not hold yet is refused before a server is changed, and the error\n" +
			"names the part. With --dry-run --offline the command prints the plan\n" +
			"without contacting a server: the targeted servers, their order and\n" +
			"batches, the services of each with their rendered definitions, and the\n" +
			"hook points that would run.",
		options: []option{
			{name: optionVersion, kind: kindValue, value: "version", def: "the version is built", meaning: "Deploy an existing version: nothing is built"},
			{name: optionRecreate, kind: kindSwitch, def: "off", meaning: "Create a new release and replace every selected service, also where nothing changed"},
			{name: optionDryRun, kind: kindSwitch, def: "off", meaning: "Print what would change and change nothing"},
			{name: optionOffline, kind: kindSwitch, def: "off", meaning: "Only with --dry-run: contact no server"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
			{name: optionSkipCapacityCheck, kind: kindSwitch, def: "off", meaning: "Turn the refusals of the capacity check into warnings"},
			{name: optionUpdateStateful, kind: kindList, value: "service", def: "none", meaning: "Update that stateful service in this deployment; may be repeated"},
			{name: optionAllowMajorVersion, kind: kindSwitch, def: "off", meaning: "Permit a detected major-version change of a stateful service"},
			{name: optionAllowIPv6Hazard, kind: kindSwitch, def: "off", meaning: "Lower the finding about the IPv6 default route from blocking to warning"},
			{name: optionWorkingTree, kind: kindSwitch, def: "off", meaning: "Build from the directory on disk"},
			{name: optionAllowDirty, kind: kindSwitch, def: "off", meaning: "Allow a working-tree build with uncommitted changes"},
			{name: optionNoCache, kind: kindSwitch, def: "off", meaning: "Build without cached layers"},
			{name: optionPull, kind: kindSwitch, def: "off", meaning: "Check for newer base images"},
		},
		globalDefaults: map[string]string{optionServers: "all servers", optionServices: "all application services"},
		examples: []string{
			"starshift deploy --version 4f2a91c",
			"starshift deploy --version 4f2a91c --servers web3,web4 --yes",
			"starshift deploy --version 4f2a91c --dry-run --offline",
			"starshift deploy --version 4f2a91c --environment production --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every targeted server serves the release, or nothing needed to change; the offline plan was printed"},
			{class: exit.Failed, when: "A step failed, and what is being served is what was served before"},
			{class: exit.Usage, when: "The command line or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a held lock, a freeze, a missing confirmation, a server that cannot be reached or fails a check, an image that cannot be resolved or pulled, a secret that cannot be resolved, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "Targeted servers were left on different releases, a service is left without a container, or a server or its lock was lost after the first change there"},
			{class: exit.LiveWithFailures, when: "Every targeted server serves the release, and a later step failed"},
		}, signalClasses("the deployment before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runDeploy,
	}
}

// deployOptions is what the command line asks of the command deploy.
type deployOptions struct {
	version  string
	recreate bool
	dryRun   bool
	offline  bool
	// unbuilt names the options of the command line that select a part
	// which this version does not hold yet.
	unbuilt []string
}

// readDeployOptions reads the options of the command and reports the
// usage errors of REL-011 that need no configuration.
func readDeployOptions(a *app, cmd *cobra.Command) (deployOptions, error) {
	var o deployOptions
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	if values := a.line.given[optionVersion]; len(values) > 0 {
		o.version = values[len(values)-1]
		if !validVersion(o.version) {
			return o, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(o.version), optionVersion),
				"a version has 1 to 128 characters: letters, digits, dots, hyphens and underscores, and it begins with a letter or a digit")
		}
	}
	o.recreate, o.dryRun, o.offline = flag(optionRecreate), flag(optionDryRun), flag(optionOffline)
	if o.offline && !o.dryRun {
		return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given without --%s", optionOffline, optionDryRun),
			"the option selects the form of a dry run that contacts no server")
	}
	for _, name := range []string{optionWorkingTree, optionAllowDirty, optionNoCache, optionPull} {
		if !flag(name) {
			continue
		}
		if o.version != "" {
			return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", name, optionVersion),
				"an existing version is deployed without a build")
		}
		o.unbuilt = append(o.unbuilt, "--"+name+": the build of an image")
	}
	for name, part := range map[string]string{
		optionSkipCapacityCheck: "the capacity check",
		optionAllowMajorVersion: "the update of a stateful service",
		optionAllowIPv6Hazard:   "the check of the IPv6 default route",
	} {
		if flag(name) {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	for name, part := range map[string]string{optionSkipHook: "hook entries", optionUpdateStateful: "the update of a stateful service"} {
		if len(a.line.given[name]) > 0 {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	slices.Sort(o.unbuilt)
	return o, nil
}

// validVersion reports whether a text can be a version: a tag of an
// image, which begins with a letter, a digit or an underscore and holds
// at most 128 letters, digits, dots, hyphens and underscores.
func validVersion(version string) bool {
	if version == "" || len(version) > 128 || version[0] == '.' || version[0] == '-' {
		return false
	}
	for i := range len(version) {
		c := version[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// notBuilt returns the refusal of a deployment that needs a part which
// this version does not hold yet. No server was contacted.
func notBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.DeployNotBuilt,
		Message:  "the deployment needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line or the configuration, or use a later version of starshift, then deploy again"}},
	}
}

func runDeploy(a *app, cmd *cobra.Command) error {
	options, err := readDeployOptions(a, cmd)
	if err != nil {
		return err
	}
	switch {
	case options.dryRun && !options.offline:
		return notBuilt([]string{"--" + optionDryRun + " without --" + optionOffline + ": the dry run that reads the servers"})
	case options.dryRun:
		return a.offlinePlan(cmd.Context(), options)
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		d := &deployRun{a: a, r: r, options: options}
		return d.run(ctx)
	})
}

// textAt returns the text of a scalar under the keys of a map of the
// effective configuration, or the empty text.
func textAt(n *config.Node, keys ...string) string {
	n = valueAt(n, keys...)
	if n == nil || n.Kind != config.KindScalar {
		return ""
	}
	return n.Text
}

// valueAt returns the value under the keys of a map of the effective
// configuration, or nil.
func valueAt(n *config.Node, keys ...string) *config.Node {
	for _, key := range keys {
		if n == nil || n.Kind != config.KindMap {
			return nil
		}
		entry, found := n.Entry(key)
		if !found {
			return nil
		}
		n = entry.Value
	}
	return n
}

// filled reports whether a value of the configuration holds something: a
// scalar, or a map or list with content.
func filled(n *config.Node) bool {
	return n != nil && (n.Kind == config.KindScalar || len(n.Entries) > 0 || len(n.Items) > 0)
}

// deployImages is the image set of a deployment as the configuration and
// the command line name it, before a server was asked.
type deployImages struct {
	// images holds one entry for each reference, with the services that
	// run it.
	images []operations.Image
	// unbuilt names what the images need that this version does not hold.
	unbuilt []string
}

// imagesOf returns the image of every enabled application service of the
// environment (docs/spec/03-build-and-images.md, IMG-001, IMG-005): the
// reference of an external image as the configuration writes it, and for
// the project image its repository with the version as the tag. A
// service whose image starshift builds, and a project image without a
// registry, which is delivered through the local registry, are named as
// not built.
func imagesOf(effective *config.Effective, inv *inventory.Inventory, version string) deployImages {
	var found deployImages
	document := effective.Document
	add := func(service, reference string) {
		for index := range found.images {
			if found.images[index].Reference == reference {
				found.images[index].Services = append(found.images[index].Services, service)
				return
			}
		}
		found.images = append(found.images, operations.Image{Services: []string{service}, Reference: reference, Registry: config.RegistryOf(reference)})
	}
	project := textAt(document, "image")
	if project == "" {
		project = textAt(document, "project")
	}
	if server := textAt(document, "registry", "server"); server != "" && config.RegistryOf(project) == "" {
		project = server + "/" + project
	}
	for _, service := range inv.Services {
		if !service.Enabled || service.Stateful {
			continue
		}
		held := valueAt(document, "services", service.Name)
		own := textAt(held, "image")
		switch {
		case valueAt(held, "build") != nil:
			found.unbuilt = append(found.unbuilt, "the service "+service.Name+" has the key build: an image of its own that is built with the version")
		case own != "":
			add(service.Name, own)
		case config.RegistryOf(project) == "":
			found.unbuilt = append(found.unbuilt, "the service "+service.Name+" runs the project image "+project+", which has no registry: the delivery through the local registry")
		default:
			add(service.Name, project+":"+version)
		}
	}
	return found
}

// unbuiltParts names what a deployment of the configuration needs that
// this version does not hold yet, beside the images: stateful services
// on a targeted server, and the keys of registry for further registries,
// separate pull credentials and the verification of signatures. The
// services with a key of a later part, such as routes, are named by the
// plan.
func unbuiltParts(effective *config.Effective, scope inventory.Scope) []string {
	var parts []string
	for _, service := range scope.Services {
		if service.Stateful {
			parts = append(parts, "the stateful service "+service.Name+" on "+strings.Join(service.Servers, ", ")+": stateful services in a deployment")
		}
	}
	registry := valueAt(effective.Document, "registry")
	for _, key := range []string{"additional", "pull", "verify"} {
		if filled(valueAt(registry, key)) {
			parts = append(parts, "the key registry."+key)
		}
	}
	return parts
}

// operatorOf returns the identity that the operator machine declares:
// the local user name and the name of the machine, 1 to 128 bytes of
// visible characters without white space
// (docs/spec/05-state-locking-and-recovery.md, STA-025).
func (a *app) operatorOf() string {
	user := a.inv.Getenv("USER")
	if user == "" {
		user = a.inv.Getenv("LOGNAME")
	}
	if user == "" {
		user = "unknown"
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	var clean strings.Builder
	for _, r := range user + "@" + host {
		if r > ' ' && r < 0x7f {
			clean.WriteRune(r)
		}
	}
	text := clean.String()
	if len(text) > 128 {
		text = text[:128]
	}
	return text
}

// deployRun is one run of the command deploy against servers.
type deployRun struct {
	a       *app
	r       *remote
	options deployOptions
}

// run makes the deployment: it fixes what is deployed from the
// configuration and the command line, which contacts no server, opens the
// presentation and the log files, connects, runs the operation, closes
// the connections and reports.
func (d *deployRun) run(ctx context.Context) error {
	a, r := d.a, d.r
	scope, err := r.inventory.Scope(a.line.given[optionServers], a.line.given[optionServices])
	if err != nil {
		return err
	}
	limited := len(a.line.given[optionServices]) > 0
	if limited {
		for _, service := range scope.Services {
			if service.Stateful {
				return invalidValue(a.line.command, fmt.Sprintf("--%s names the stateful service %s", optionServices, service.Name),
					"a deployment selects application services; a stateful service is created where it is missing and otherwise left as it is")
			}
		}
	}
	parts := slices.Clone(d.options.unbuilt)
	if d.options.version == "" {
		parts = append(parts, "a deployment without --"+optionVersion+": the build of the version")
	}
	images := imagesOf(r.effective, r.inventory, d.options.version)
	parts = append(parts, images.unbuilt...)
	parts = append(parts, unbuiltParts(r.effective, scope)...)
	if len(parts) > 0 {
		return notBuilt(parts)
	}
	// A definition that cannot be rendered is found before a server is
	// contacted: the manifest of the release is made of every one.
	if err := d.renders(images.images); err != nil {
		return err
	}

	operation, err := lock.NewOperation()
	if err != nil {
		return fmt.Errorf("create the operation identifier: %w", err)
	}
	known := &secret.Set{}
	definitions, err := secret.Definitions(r.effective)
	if err != nil {
		return fmt.Errorf("read the secrets of the configuration: %w", err)
	}
	resolver := secret.NewResolver(secret.Options{
		Definitions: definitions,
		Root:        r.root,
		Home:        a.inv.AccountHome,
		Lookup:      a.lookupEnv,
		Environ:     a.inv.Environ,
		Project:     r.config.Project,
		Environment: r.environment,
		Operation:   operation,
		Known:       known,
	})

	presentation, closeLogs, err := d.present(operation)
	if err != nil {
		return err
	}
	// From here on the events of the stop reach the presentation.
	defer a.ending.present(presentation.Emit)()

	presentation.Emit(output.PhaseStarted{Phase: output.PhaseValidate})
	presentation.Emit(output.PhaseFinished{Phase: output.PhaseValidate, State: output.StateDone})
	for _, phase := range []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish} {
		presentation.Emit(output.PhaseFinished{Phase: phase, State: output.StateSkipped})
	}

	// The command acts on the servers of the scope: those that are
	// selected and on which a selected service is placed.
	r.servers = scope.Servers
	contacts, err := r.connect(ctx)
	if err != nil {
		_, _ = presentation.Finish(output.Final{Class: exit.ClassOf(err)})
		closeLogs()
		return err
	}
	reached := newReach(contacts)

	engines, err := transport.NewProjectEngines(r.root)
	if err != nil {
		_, _ = presentation.Finish(output.Final{Class: exit.Failed})
		closeLogs()
		return fmt.Errorf("prepare the record of the engine identities: %w", err)
	}
	request := operations.Request{
		Operation: operation,
		Plan: planner.Request{
			Effective: r.effective,
			Inventory: r.inventory,
			Scope:     scope,
			Options: planner.Options{
				Recreate:          d.options.recreate,
				LimitedToServers:  len(a.line.given[optionServers]) > 0,
				LimitedToServices: limited,
			},
			Release: planner.Release{Version: d.options.version, Operator: a.operatorOf(), ToolVersion: a.inv.Build.Version},
		},
		LockWait:    d.lockWait(),
		Confirm:     confirms(r.effective),
		Yes:         len(a.line.given[optionYes]) > 0,
		Answers:     a.inv.Stdin,
		Servers:     reached,
		Events:      presentation,
		Images:      images.images,
		Credentials: credentialsOf(r.effective, resolver),
		Secrets:     resolved{resolver: resolver, messages: a.messages},
		Engines:     engines.WithSleep(a.inv.Sleep),
		Redact:      redactor(known),
	}

	// The presentation is told of the time about once a second while the
	// operation works.
	ticking, stopTicking := context.WithCancel(context.WithoutCancel(ctx))
	var ticker sync.WaitGroup
	ticker.Go(func() {
		tick := time.NewTicker(tickInterval)
		defer tick.Stop()
		for {
			select {
			case <-ticking.Done():
				return
			case <-tick.C:
				presentation.Tick()
			}
		}
	})
	result := operations.Deploy(ctx, request)
	stopTicking()
	ticker.Wait()

	// The connections are closed and the runtime directory is removed
	// before the result is reported, also after a signal.
	if err := reached.close(); err != nil {
		presentation.Emit(output.Warned{Code: "ssh.close_failed", Message: fmt.Sprintf("the engine streams of the invocation could not be closed in an orderly way: %v", err)})
	}
	if err := r.close(ctx); err != nil {
		presentation.Emit(output.Warned{Code: "ssh.close_failed", Message: fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", err)})
	}
	summary, _ := presentation.Finish(result.Final())
	closeLogs()
	if a.form == outputJSON {
		// The exit class of the command stands, whether or not the
		// document could be written.
		_ = output.WriteDocument(a.inv.Stdout, operations.NewDocument(a.inv.Build.Version, summary, result))
	}
	return ended(result)
}

// ended returns the error with which a command that ran an operation
// ends: nil for the exit class 0, and otherwise the error that carries
// the exit class of the command. The presentation has reported every
// error of the operation.
func ended(result operations.Result) error {
	err := result.Err()
	if err == nil {
		return nil
	}
	var primary *exit.StructuredError
	if !errors.As(err, &primary) {
		return err
	}
	return &reportedError{err: primary, class: result.Class}
}

// renders checks that the definition of every enabled application service
// can be rendered, with a placeholder in the place of the digest of its
// image. A service that uses a key of a later part is left to the plan,
// which names it with its server.
func (d *deployRun) renders(images []operations.Image) error {
	const placeholder = "@sha256:0000000000000000000000000000000000000000000000000000000000000000"
	references := map[string]definition.Image{}
	for _, image := range images {
		name, _, _ := strings.Cut(image.Reference, "@")
		for _, service := range image.Services {
			references[service] = definition.Image{Reference: name + placeholder}
		}
	}
	_, err := definition.NewManifest(definition.ManifestRequest{
		Effective: d.r.effective,
		Inventory: d.r.inventory,
		Version:   d.options.version,
		Images:    references,
	})
	var unsupported *definition.UnsupportedError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &unsupported):
		return notBuilt([]string{"the service " + unsupported.Service + " uses the key " + unsupported.Key + " (" + unsupported.Requirement + ")"})
	default:
		return fmt.Errorf("render the definitions of the release: %w", err)
	}
}

// lockWait returns the value of --lock-wait, or zero without the option.
// The command line was checked before, so the option has one valid
// value.
func (d *deployRun) lockWait() time.Duration {
	values := d.a.line.given[optionLockWait]
	if len(values) == 0 {
		return 0
	}
	wait, _ := parseDuration(values[0])
	return wait
}

// confirms reports whether the selected environment demands a
// confirmation of every change (docs/spec/01-configuration.md, CFG-025).
func confirms(effective *config.Effective) bool {
	return textAt(effective.Document, "environments", effective.Environment, "confirm") == "true" || textAt(effective.Document, "confirm") == "true"
}

// present opens the log files of the invocation and returns its
// presentation with the function that closes the files
// (docs/spec/15-cli-and-output.md, CLI-017 to CLI-020, CLI-025,
// CLI-034).
func (d *deployRun) present(operation string) (*output.Run, func(), error) {
	a, r := d.a, d.r
	var sinks []output.LogSink
	var files []*output.LogFile
	var raised []output.WarningEntry
	logFile := ""
	local, warnings, err := output.OpenLogFile(output.ReadLogEnvironment(a.inv.Getenv), output.LogName{Started: a.started, Command: commandDeploy, Operation: operation}, a.inv.Now())
	if err != nil {
		return nil, nil, err
	}
	raised = append(raised, warnings...)
	if local != nil {
		files = append(files, local)
		sinks = append(sinks, output.LogSink{Name: local.Path(), Writer: local})
		logFile = local.Path()
	}
	if values := a.line.given[optionLogFile]; len(values) > 0 {
		named, warnings := output.OpenNamedLogFile(values[0])
		raised = append(raised, warnings...)
		if named != nil {
			files = append(files, named)
			sinks = append(sinks, output.LogSink{Name: named.Path(), Writer: named})
		}
	}
	setup := output.RunSetup{
		Header: output.Header{
			ToolVersion: a.inv.Build.Version,
			Command:     commandDeploy,
			Arguments:   slices.Clone(a.inv.Args),
			Project:     r.config.Project,
			Environment: r.environment,
			Platform:    runtime.GOOS + "/" + runtime.GOARCH,
			Operation:   operation,
		},
		Settings: a.settings,
		Stderr:   a.inv.Stderr,
		Logs:     sinks,
		LogFile:  logFile,
		Now:      a.inv.Now,
		Started:  a.started,
	}
	if a.form != outputJSON {
		setup.Stdout = a.inv.Stdout
	}
	presentation := output.NewRun(setup)
	for _, warning := range raised {
		presentation.Emit(output.Warned{Code: warning.Code, Message: warning.Message})
	}
	closeLogs := func() {
		for _, file := range files {
			// A log file that cannot be closed fails no command.
			_ = file.Close()
		}
	}
	return presentation, closeLogs, nil
}

// resolved gives an operation the secrets of the invocation.
type resolved struct {
	resolver *secret.Resolver
	messages *output.Messages
}

// Resolve resolves the named secrets and returns the error of every
// failure.
func (s resolved) Resolve(ctx context.Context, names []string) []*exit.StructuredError {
	report, err := s.resolver.Resolve(ctx, names...)
	var failures []*exit.StructuredError
	for _, failure := range report.Failures {
		failures = append(failures, failure.Err)
	}
	for _, name := range report.Unfiltered {
		// The warning names the secret, never its value (SCT-028).
		_ = s.messages.Warning(fmt.Sprintf("the secret %s, or a line of it, is shorter than 6 bytes and is not replaced in relayed output", name))
	}
	if err != nil && len(failures) == 0 {
		failures = append(failures, structured(err))
	}
	return failures
}

// Value returns the value of a secret that was resolved.
func (s resolved) Value(name string) (engine.Secret, bool) {
	value, found := s.resolver.Value(name)
	if !found {
		return nil, false
	}
	return value, true
}

// credentialsOf returns the credentials that the configuration declares
// for the registry of the project image, resolved from their secrets
// when a server first has to contact that registry
// (docs/spec/03-build-and-images.md, IMG-002, IMG-031). Credentials that
// are declared for one registry are never sent for another.
func credentialsOf(effective *config.Effective, resolver *secret.Resolver) operations.Credentials {
	registry := valueAt(effective.Document, "registry")
	address := textAt(registry, "server")
	if address == "" {
		address = config.RegistryOf(textAt(effective.Document, "image"))
	}
	password := textAt(registry, "password", "secret")
	username := valueAt(registry, "username")
	return func(ctx context.Context, asked string) (engine.RegistryAuth, []*exit.StructuredError) {
		if address == "" || password == "" || !strings.EqualFold(asked, address) {
			return engine.RegistryAuth{}, nil
		}
		names := []string{password}
		user := textAt(username, "secret")
		if user != "" {
			names = append(names, user)
		}
		report, err := resolver.Resolve(ctx, names...)
		var failures []*exit.StructuredError
		for _, failure := range report.Failures {
			failures = append(failures, failure.Err)
		}
		if err != nil && len(failures) == 0 {
			failures = append(failures, structured(err))
		}
		if len(failures) > 0 {
			return engine.RegistryAuth{}, failures
		}
		auth := engine.RegistryAuth{Registry: address}
		if value, found := resolver.Value(password); found {
			auth.Password = value
		}
		switch {
		case user != "":
			if value, found := resolver.Value(user); found {
				auth.Username = value
			}
		case username != nil && username.Kind == config.KindScalar:
			// A user name that the configuration writes as a string is
			// no secret; it travels in the type of one.
			auth.Username = secret.New([]byte(username.Text))
		}
		return auth, nil
	}
}

// redactor returns the function that replaces every known form of a
// resolved secret in a text that came from a container
// (docs/spec/12-secrets.md, SCT-028).
func redactor(known *secret.Set) func(text string) string {
	return func(text string) string {
		var out bytes.Buffer
		filter := secret.NewFilter(&out, known)
		if _, err := filter.Write([]byte(text)); err != nil {
			return "[output withheld: it could not be filtered]"
		}
		if err := filter.Close(); err != nil {
			return "[output withheld: it could not be filtered]"
		}
		return out.String()
	}
}

// offlinePlan prints the plan of deploy --dry-run --offline
// (docs/spec/04-deployment-and-releases.md, REL-042): it loads the
// configuration and computes the plan without contacting a server or a
// registry, without resolving a secret, without running a hook and
// without taking a lock.
func (a *app) offlinePlan(ctx context.Context, options deployOptions) error {
	call := a.call()
	loaded, err := static.Load(ctx, call)
	if err != nil {
		return err
	}
	loaded.WriteWarnings(call)
	inv, err := inventory.New(loaded.Effective)
	if err != nil {
		return fmt.Errorf("build the inventory: %w", err)
	}
	scope, err := inv.Scope(a.line.given[optionServers], a.line.given[optionServices])
	if err != nil {
		return err
	}
	if options.version == "" {
		return notBuilt([]string{"a plan without --" + optionVersion + ": the version that a build gives"})
	}
	limited := len(a.line.given[optionServices]) > 0
	// The digest of an image is known without a registry only where the
	// configuration names it.
	images := map[string]definition.Image{}
	for _, image := range imagesOf(loaded.Effective, inv, options.version).images {
		if digest, named := definition.Digest(image.Reference); named {
			name, _, _ := strings.Cut(image.Reference, "@")
			if colon := strings.LastIndexByte(name, ':'); colon > strings.LastIndexByte(name, '/') {
				name = name[:colon]
			}
			for _, service := range image.Services {
				images[service] = definition.Image{Reference: name + "@" + digest}
			}
		}
	}
	plan, err := planner.Offline(planner.Request{
		Mode:      planner.ModeOffline,
		Effective: loaded.Effective,
		Inventory: inv,
		Scope:     scope,
		Options: planner.Options{
			Recreate:          options.recreate,
			LimitedToServers:  len(a.line.given[optionServers]) > 0,
			LimitedToServices: limited,
		},
		Release: planner.Release{Version: options.version, Images: images, Operator: a.operatorOf(), ToolVersion: a.inv.Build.Version},
	})
	if err != nil {
		return err
	}
	if a.form != outputJSON {
		p := &printer{w: a.inv.Stdout}
		p.printf("%s", plan.Text())
		for _, warning := range loaded.Warnings {
			p.printf("Warning of the validation: %s\n", loaded.Redact(warning.String()))
		}
		return p.err
	}
	result := operations.Result{
		Version:    options.version,
		Class:      exit.Success,
		Outcome:    output.OutcomeUnchanged,
		StateAfter: output.AfterUnchanged,
		Plan:       plan,
	}
	summary := output.Summary{
		Command:     commandDeploy,
		Project:     loaded.Config.Project,
		Environment: loaded.Environment,
		Started:     a.started,
		Finished:    a.inv.Now(),
	}
	for _, warning := range loaded.Warnings {
		summary.Warnings = append(summary.Warnings, output.WarningEntry{Code: output.WarningCode(warning.Code), Message: loaded.Redact(warning.String())})
	}
	return output.WriteDocument(a.inv.Stdout, operations.NewDocument(a.inv.Build.Version, summary, result))
}
