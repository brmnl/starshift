package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/cosign"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/localdocker"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/transfer"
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
		synopsis: "starshift deploy [--version <version>] [--working-tree] [--allow-dirty] [--no-cache] [--pull] [--servers <selection>] [--services <selection>] [--recreate] [--yes] [--lock-wait <duration>] [--dry-run --offline] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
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
			"With --version the command deploys an existing version and builds\n" +
			"nothing. Without it the command builds the project image from a\n" +
			"snapshot of the commit. It publishes the image under the version tag\n" +
			"to its registry, where the version is not published yet, or, for a\n" +
			"project without a registry, delivers it through a local registry on\n" +
			"127.0.0.1 of this machine, which each server reaches through its SSH\n" +
			"connection. A stateful service that its server lacks is created before\n" +
			"an application service is touched, and an existing one is left as it\n" +
			"is. A service that needs a part which this version does not hold yet is\n" +
			"refused before a server is changed, and the error names the part.\n" +
			"\n" +
			"The entries of the hook points run on this machine; entries with\n" +
			"in: release are refused in this version.\n" +
			"\n" +
			"With --dry-run --offline the command prints the plan\n" +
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
			{class: exit.LiveWithFailures, when: "Every targeted server serves the release, and a later step failed, such as writing the result"},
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
	// workingTree, allowDirty, noCache and pull are the options of a
	// deployment that builds (IMG-022).
	workingTree bool
	allowDirty  bool
	noCache     bool
	pull        bool
	// allowRouteHazard is the option --allow-ipv6-route-hazard (NET-036).
	allowRouteHazard bool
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
		if flag(name) && o.version != "" {
			return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", name, optionVersion),
				"an existing version is deployed without a build")
		}
	}
	o.workingTree, o.allowDirty, o.noCache, o.pull = flag(optionWorkingTree), flag(optionAllowDirty), flag(optionNoCache), flag(optionPull)
	o.allowRouteHazard = flag(optionAllowIPv6Hazard)
	for name, part := range map[string]string{
		optionSkipCapacityCheck: "the capacity check",
		optionAllowMajorVersion: "the update of a stateful service",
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
// environment, and of every enabled stateful service on one of the
// targeted servers (docs/spec/03-build-and-images.md, IMG-001, IMG-005): the
// reference of an external image as the configuration writes it, and for
// the project image its repository with the version as the tag. A
// service whose image starshift builds, and a project image without a
// registry, which is delivered through the local registry, are named as
// not built.
func imagesOf(effective *config.Effective, inv *inventory.Inventory, scope inventory.Scope, version string) deployImages {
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
		if !service.Enabled || service.Stateful && !targeted(scope, service.Name) {
			continue
		}
		held := valueAt(document, "services", service.Name)
		own := textAt(held, "image")
		switch {
		case valueAt(held, "build") != nil:
			found.unbuilt = append(found.unbuilt, "the service "+service.Name+" has the key build: an image of its own that is built with the version")
		case own != "":
			add(service.Name, own)
		case config.RegistryOf(project) == "" && service.Stateful:
			// The build delivers the project image to application services
			// only, so the service is named also where the command builds.
			found.unbuilt = append(found.unbuilt, "the stateful service "+service.Name+" runs the project image "+project+", which has no registry: the delivery of that image to a stateful service")
		case config.RegistryOf(project) == "":
			found.unbuilt = append(found.unbuilt, "the service "+service.Name+" runs the project image "+project+", which has no registry: the delivery through the local registry")
		default:
			add(service.Name, project+":"+version)
		}
	}
	return found
}

// targeted reports whether a service is placed on a targeted server.
func targeted(scope inventory.Scope, service string) bool {
	return slices.ContainsFunc(scope.Services, func(placed inventory.Service) bool { return placed.Name == service })
}

// unbuiltParts names what a deployment of the configuration needs that
// this version does not hold yet, beside the images: the keys of registry
// for further registries, separate pull credentials and the verification
// of signatures. The services with a key of a later part, such as routes,
// are named by the plan.
func unbuiltParts(effective *config.Effective) []string {
	var parts []string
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
// configuration and the command line, which contacts no server, and runs
// the operation on the servers of its scope.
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
	images := imagesOf(r.effective, r.inventory, scope, d.options.version)
	var p *publisher
	if d.options.version == "" {
		// A deployment that builds builds the project image and delivers
		// it through the local registry (IMG-022, IMG-032).
		plan := readBuildPlan(r.effective, r.inventory, d.options)
		parts = append(parts, plan.unbuilt...)
		declared, err := hook.Entries(r.effective)
		if err != nil {
			return fmt.Errorf("read the hook entries: %w", err)
		}
		for _, entry := range declared[hook.PreSwitch] {
			if entry.In != hook.InLocal {
				// The operation refuses this entry, which would be after
				// the publication.
				parts = append(parts, "the "+string(hook.PreSwitch)+" entry "+entry.ID+", which runs in a container of the new release")
			}
		}
		for _, part := range images.unbuilt {
			if !strings.Contains(part, "the delivery through the local registry") {
				parts = append(parts, part)
			}
		}
		images.images = slices.DeleteFunc(images.images, func(image operations.Image) bool {
			return slices.ContainsFunc(image.Services, func(service string) bool { return slices.Contains(plan.services, service) })
		})
		placeholder := operations.Image{Services: plan.services, Reference: transfer.Registry(plan.port) + "/" + plan.repository, Registry: transfer.Registry(plan.port)}
		if plan.registry != "" {
			placeholder = operations.Image{Services: plan.services, Reference: plan.repository, Registry: plan.registry}
		}
		p = &publisher{a: a, r: r, plan: plan, options: d.options, docker: localdocker.New(localdocker.NewEnvironment(a.inv.Getenv), 0)}
		defer func() { _ = p.close(context.WithoutCancel(ctx)) }()
		if len(parts) == 0 {
			if err := d.renders(append(slices.Clone(images.images), placeholder)); err != nil {
				return err
			}
		}
	} else {
		parts = append(parts, images.unbuilt...)
	}
	parts = append(parts, unbuiltParts(r.effective)...)
	// The settings of the shared ingress concern a deployment whose
	// configuration has a service with a route (ING-001).
	shared, unapplied, err := ingress.ConfigOf(r.effective.Document)
	if err != nil {
		return fmt.Errorf("read the settings of the shared ingress: %w", err)
	}
	if routesDeclared(r.effective) {
		for _, key := range unapplied {
			parts = append(parts, "the key "+key)
		}
	}
	if len(parts) > 0 {
		return notBuilt(parts)
	}
	// A definition that cannot be rendered is found before a server is
	// contacted: the manifest of the release is made of every one.
	if p == nil {
		if err := d.renders(images.images); err != nil {
			return err
		}
	}
	work := operating{command: commandDeploy, hooks: true, variables: hook.Variables{Version: d.options.version}, skipped: []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish}}
	if p != nil {
		work.skipped = nil
		work.publish = p.publish
	}
	// The command acts on the servers of the scope: those that are
	// selected and on which a selected service is placed.
	r.servers = scope.Servers
	for _, service := range scope.Services {
		if !service.Stateful {
			work.variables.Services = append(work.variables.Services, service.Name)
		}
	}
	work.run = func(ctx context.Context, s *session) finished {
		version, request := d.options.version, operations.Request{}
		if p != nil {
			version = p.result.version
			images.images = append(images.images, p.result.images...)
			if p.result.registry != nil {
				request.Delivery = delivery{registry: p.result.registry}
			}
		}
		return a.operated(s, operations.Deploy(ctx, operations.Request{
			Delivery:  request.Delivery,
			Operation: s.operation,
			Plan: planner.Request{
				Effective: r.effective,
				Inventory: r.inventory,
				Scope:     scope,
				Options: planner.Options{
					Recreate:          d.options.recreate,
					LimitedToServers:  len(a.line.given[optionServers]) > 0,
					LimitedToServices: limited,
				},
				Release: planner.Release{Version: version, Operator: a.operatorOf(), ToolVersion: a.inv.Build.Version},
			},
			LockWait:    a.lockWait(),
			Confirm:     confirms(r.effective),
			Yes:         len(a.line.given[optionYes]) > 0,
			Answers:     a.inv.Stdin,
			Servers:     s.reached,
			Events:      s.presentation,
			Images:      images.images,
			Credentials: credentialsOf(r.effective, s.resolver),
			Secrets:     resolved{resolver: s.resolver, messages: a.messages},
			Engines:     s.engines,
			Redact:      redactor(s.known),
			Hooks:       s.hooks,
			Ingress:     a.ingressRequest(shared),

			AllowRouteHazard: d.options.allowRouteHazard,
		}))
	}
	return a.operate(ctx, r, work)
}

// routesDeclared reports whether the configuration of the environment
// declares a service with a route.
func routesDeclared(effective *config.Effective) bool {
	services := valueAt(effective.Document, "services")
	if services == nil {
		return false
	}
	for _, entry := range services.Entries {
		if routes := valueAt(entry.Value, "routes"); routes != nil && len(routes.Items) > 0 {
			return true
		}
	}
	return false
}

// ingressRequest returns what the command states about the shared
// ingress: its settings, the repository of the image of the project, and
// the verification of the signature of that image by cosign where the
// search path of the invocation holds the program (ING-002).
func (a *app) ingressRequest(settings ingress.Config) operations.Ingress {
	request := operations.Ingress{Config: settings, Repository: a.inv.hooks.ingressRepository, ACME: a.inv.hooks.acme, Lookup: a.inv.hooks.lookup, Connect: a.inv.hooks.connect}
	verifier := cosign.New(cosign.NewEnvironment(a.inv.Getenv), 0)
	if path, found := verifier.Path(); found {
		request.Cosign, request.Verify = path, verifier.Verify
	}
	return request
}

// renders checks that the definition of every enabled application service
// can be rendered, with a placeholder in the place of the digest of its
// image. A service that uses a key of a later part is left to the plan,
// which names it with its server.
func (d *deployRun) renders(images []operations.Image) error {
	// The version of a deployment that builds is known after the build;
	// a placeholder takes its place here.
	version := d.options.version
	if version == "" {
		version = "0"
	}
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
		Version:   version,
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
	for _, image := range imagesOf(loaded.Effective, inv, scope, options.version).images {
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
