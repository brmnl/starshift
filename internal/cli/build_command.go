package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

func buildCommand() command {
	return command{
		name:     commandBuild,
		group:    groupReleases,
		purpose:  "Build and publish the versioned images",
		synopsis: "starshift build [--services <selection>] [--version <version>] [--working-tree] [--allow-dirty] [--no-cache] [--pull] [--skip-hook <name>]... [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Builds the project image of the selected environment on this machine with\n" +
			"Buildx, from a snapshot of the commit or, with --working-tree, from the\n" +
			"directory on disk, and publishes it to its registry under the version\n" +
			"tag. The version is --version, STARSHIFT_VERSION or the commit. The\n" +
			"version tag is looked up first: a version that is already published is\n" +
			"not built again, and a version tag that names another image is never\n" +
			"moved. For a project without a registry the image is built and not\n" +
			"published, and a later deployment builds it again. The command contacts\n" +
			"no server. The output of the build is shown as it is produced; the\n" +
			"result states the version and, for the image, its repository, its image\n" +
			"ID, its reference with the release digest, its media type, its\n" +
			"platforms, and whether it was built and published.\n" +
			"\n" +
			"The entries of pre-build run before the build, and those of post-build\n" +
			"on the built image before it is published: when one fails, nothing is\n" +
			"published. Neither runs for a version that is already published. The\n" +
			"entries of on-failure and finally run when the command has ended.",
		options: []option{
			{name: optionVersion, kind: kindValue, value: "version", def: "STARSHIFT_VERSION, or the commit", meaning: "The version of the build"},
			{name: optionWorkingTree, kind: kindSwitch, def: "off", meaning: "Build from the directory on disk"},
			{name: optionAllowDirty, kind: kindSwitch, def: "off", meaning: "Allow a working-tree build with uncommitted changes"},
			{name: optionNoCache, kind: kindSwitch, def: "off", meaning: "Build without cached layers"},
			{name: optionPull, kind: kindSwitch, def: "off", meaning: "Check for newer base images"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServices: "all versioned images with building enabled"},
		examples: []string{
			"starshift build",
			"starshift build --version 1.4.0 --environment production",
			"starshift build --working-tree --allow-dirty --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The image was published or was already published; without a registry it was built and checked"},
			{class: exit.Failed, when: "The build, the push or a hook entry failed, the registry could not be reached or rejected the credentials, the published image is not the built one, or the result could not be written"},
			{class: exit.Usage, when: "The command line, a selection or the version is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "A missing prerequisite, a refused source, a version tag that names another image, a published version with --no-cache or --pull, or a part that this version does not hold yet"},
		}, signalClasses("the build before it was published")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers or builds: the version, the lifecycle phases, and for the command build one entry for each versioned image.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runBuild,
	}
}

// readBuildOptions reads the options of the command build.
func readBuildOptions(a *app, cmd *cobra.Command) (deployOptions, error) {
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
	o.workingTree, o.allowDirty, o.noCache, o.pull = flag(optionWorkingTree), flag(optionAllowDirty), flag(optionNoCache), flag(optionPull)
	if len(a.line.given[optionSkipHook]) > 0 {
		o.unbuilt = append(o.unbuilt, "--"+optionSkipHook+": hook entries")
	}
	return o, nil
}

func runBuild(a *app, cmd *cobra.Command) error {
	options, err := readBuildOptions(a, cmd)
	if err != nil {
		return err
	}
	limit, err := a.timeLimit()
	if err != nil {
		return err
	}
	if !a.ending.enter() {
		return stop.ErrEnded
	}
	ctx := cmd.Context()
	if limit.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = a.withTimeLimit(ctx, limit)
		defer cancel()
		defer context.AfterFunc(ctx, func() {
			if _, ended := stop.Reason(ctx); ended {
				a.ending.begin()
			}
		})()
	}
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
	scope, err := inv.Scope(nil, a.line.given[optionServices])
	if err != nil {
		return err
	}
	root, err := filepath.Abs(loaded.Config.Source.Root)
	if err != nil {
		return fmt.Errorf("find the project root: %w", err)
	}
	r := &remote{config: loaded.Config, environment: loaded.Environment, warnings: loaded.Warnings, effective: loaded.Effective, inventory: inv, root: root}
	plan := readBuildPlan(loaded.Effective, inv, options)
	parts := slices.Clone(options.unbuilt)
	for _, part := range plan.unbuilt {
		// The command build starts no local registry.
		if !strings.Contains(part, "registry.transfer.image") {
			parts = append(parts, part)
		}
	}
	for _, service := range scope.Services {
		if valueAt(loaded.Effective.Document, "services", service.Name, "build") != nil {
			parts = append(parts, "the service "+service.Name+" has the key build: an image of its own that is built with the version")
		}
	}
	if len(parts) > 0 {
		return buildNotBuilt(parts)
	}
	// With --services, the project image is built where a selected service
	// runs it.
	if len(a.line.given[optionServices]) > 0 {
		plan.services = slices.DeleteFunc(plan.services, func(name string) bool {
			return !slices.ContainsFunc(scope.Services, func(s inventory.Service) bool { return s.Name == name })
		})
	}
	environment := transport.NewEnvironment(a.inv.Getenv)
	// The command build starts no local registry, so a directory that
	// names one stays (IMG-037, IMG-039).
	if err := transport.RemoveStaleRuntimeDirs(environment, keepTransfers); err != nil {
		_ = a.messages.Debug(fmt.Sprintf("Runtime directories of earlier invocations were not removed: %v.", err))
	}
	runtime, err := transport.NewRuntimeDir(environment)
	if err != nil {
		return err
	}
	forget := stop.AtOnce(ctx, func() { _ = runtime.Remove() })
	defer func() {
		forget()
		_ = runtime.Remove()
	}()
	r.runtimeDir = runtime.Path()
	p := &publisher{a: a, r: r, plan: plan, options: options, docker: localdocker.New(localdocker.NewEnvironment(a.inv.Getenv), 0), command: commandBuild}
	defer func() { _ = p.close(context.WithoutCancel(ctx)) }()
	return a.runBuild(ctx, r, p)
}

// buildNotBuilt returns the refusal of a build that needs a part which
// this version does not hold yet.
func buildNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.BuildNotBuilt,
		Message:  "the build needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "nothing was built, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the configuration, or use a later version of starshift, then build again"}},
	}
}

// runBuild runs the phases of the command build with its presentation
// and reports the result (IMG-022).
func (a *app) runBuild(ctx context.Context, r *remote, p *publisher) error {
	operation, err := lock.NewOperation()
	if err != nil {
		return fmt.Errorf("create the operation identifier: %w", err)
	}
	definitions, err := secret.Definitions(r.effective)
	if err != nil {
		return fmt.Errorf("read the secrets of the configuration: %w", err)
	}
	known := &secret.Set{}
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
	presentation, closeLogs, err := a.presentRun(r, commandBuild, operation, false)
	if err != nil {
		return err
	}
	defer a.ending.present(presentation.Emit)()
	presentation.Emit(output.PhaseStarted{Phase: output.PhaseValidate})
	presentation.Emit(output.PhaseFinished{Phase: output.PhaseValidate, State: output.StateDone})
	s := &session{operation: operation, resolver: resolver, known: known, presentation: presentation, at: string(output.PhaseValidate)}
	if s.hooks, err = a.hooksOf(r, operating{command: commandBuild}, s, definitions); err != nil {
		_, _ = presentation.Finish(output.Final{Class: exit.ClassOf(err)})
		closeLogs()
		return err
	}
	if len(p.plan.services) > 0 {
		err = cutShort(ctx, p.publish(ctx, s))
	} else {
		for _, phase := range []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish} {
			presentation.Emit(output.PhaseFinished{Phase: phase, State: output.StateSkipped})
		}
	}
	class := exit.ClassOf(err)
	ending := operations.Ending{Outcome: output.OutcomeSucceeded}
	if err != nil {
		ending = endingOf(err, s.at)
	}
	a.ending.after()
	s.hooks.Close(ctx, ending)
	if err != nil {
		_, _ = presentation.Finish(output.Final{Class: class})
		closeLogs()
		return err
	}
	result := operations.Result{Operation: operation, Version: p.result.version, Class: exit.Success, Outcome: output.OutcomeSucceeded, StateAfter: output.AfterUnchanged, Hooks: s.hooks.Results()}
	images := p.images()
	final := output.Final{Class: class, Write: func(summary output.Summary) error {
		if a.form == outputJSON {
			doc := operations.NewDocument(a.inv.Build.Version, summary, result)
			doc.Images = images
			return output.WriteDocument(a.inv.Stdout, doc)
		}
		pr := &printer{w: a.inv.Stdout}
		pr.printf("%s", buildText(p.result.version, images, p.plan.registry == ""))
		return pr.err
	}}
	return a.conclude(presentation, closeLogs, final, builtStanding(operation, images), nil)
}

// builtStanding states what a build has done, for the error of a result
// that cannot be written. It changed no server.
func builtStanding(operation string, images []operations.ImageEntry) *standing {
	done := []string{"no server was changed"}
	for _, image := range images {
		switch {
		case image.Published:
			done = append(done, "the image was published as "+*image.Reference)
		case image.Built:
			done = append(done, "the image "+image.Repository+" was built and was not published")
		}
	}
	return &standing{observed: strings.Join(done, "; "), scope: exit.Scope{Operation: operation}}
}

// images returns the entries of the images of the invocation.
func (p *publisher) images() []operations.ImageEntry {
	if len(p.plan.services) == 0 {
		return []operations.ImageEntry{}
	}
	entry := operations.ImageEntry{
		Repository: p.plan.repository,
		ImageID:    output.Optional(p.result.imageID),
		Platforms:  slices.Clone(p.plan.platforms),
		Built:      p.result.imageID != "",
	}
	if published := p.result.published; published.Digest != "" {
		entry.Reference = output.Optional(published.Reference)
		entry.MediaType = output.Optional(published.MediaType)
		entry.Published = true
		if len(published.Platforms) > 0 {
			entry.Platforms = slices.Clone(published.Platforms)
		}
	}
	if entry.Platforms == nil {
		entry.Platforms = []string{}
	}
	return []operations.ImageEntry{entry}
}

// buildText returns the result of the command build as text.
func buildText(version string, images []operations.ImageEntry, unpublished bool) string {
	var b strings.Builder
	if version != "" {
		fmt.Fprintf(&b, "Version: %s\n", version)
	}
	if len(images) == 0 {
		b.WriteString("No selected service runs a versioned image; nothing was built.\n")
	}
	value := func(text *string) string {
		if text == nil {
			return "none"
		}
		return *text
	}
	yes := func(flag bool) string {
		if flag {
			return "yes"
		}
		return "no"
	}
	for _, image := range images {
		fmt.Fprintf(&b, "\nImage %s\n", image.Repository)
		fmt.Fprintf(&b, "  Image ID:    %s\n", value(image.ImageID))
		fmt.Fprintf(&b, "  Reference:   %s\n", value(image.Reference))
		fmt.Fprintf(&b, "  Media type:  %s\n", value(image.MediaType))
		fmt.Fprintf(&b, "  Platforms:   %s\n", strings.Join(image.Platforms, ", "))
		fmt.Fprintf(&b, "  Built:       %s\n", yes(image.Built))
		fmt.Fprintf(&b, "  Published:   %s\n", yes(image.Published))
	}
	if unpublished && len(images) > 0 {
		b.WriteString("\nThe image has no registry and was not published; a deployment builds it again.\n")
	}
	return b.String()
}
