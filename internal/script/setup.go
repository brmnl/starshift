package script

import (
	"strconv"
	"strings"
)

// DockerKeyFingerprint is the fingerprint of the key that signs the
// packages of Docker, as starshift knows it. The setup script compares the
// key that it downloads with it.
const DockerKeyFingerprint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"

// setupName is the name of starshift as the setup script carries it. The
// state directory of the script is the directory of this name below
// /var/lib.
const setupName = "starshift"

// setupScriptName is the stable name of the setup script.
const setupScriptName = "server-setup"

// SetupStep is one step of the setup script. Its value is the number of
// the step in docs/spec/02-servers-and-ssh.md, HST-047.
type SetupStep int

// The steps of the setup script.
const (
	// SetupTools refreshes the package lists and installs ca-certificates
	// and curl.
	SetupTools SetupStep = iota + 1
	// SetupKey downloads the key that signs the packages of Docker and
	// stores it.
	SetupKey
	// SetupSource writes the package source of Docker.
	SetupSource
	// SetupEngine installs Docker Engine and verifies it.
	SetupEngine
	// SetupAccess adds the account to the group of the Docker socket.
	SetupAccess
	// SetupDirectory creates the state directory.
	SetupDirectory
	// SetupVersion completes the state directory for the engine of the
	// server.
	SetupVersion
)

// SetupSteps is a set of steps of the setup script. The zero value is the
// empty set.
type SetupSteps struct {
	// set holds one bit for each step: the bit with the number of the step.
	set uint8
}

// NewSetupSteps returns the set of the given steps. A value that is no
// step is left out.
func NewSetupSteps(steps ...SetupStep) SetupSteps {
	var s SetupSteps
	for _, step := range steps {
		if step >= SetupTools && step <= SetupVersion {
			s.set |= 1 << uint(step)
		}
	}
	return s
}

// AllSetupSteps returns the set of every step.
func AllSetupSteps() SetupSteps {
	return NewSetupSteps(SetupTools, SetupKey, SetupSource, SetupEngine, SetupAccess, SetupDirectory, SetupVersion)
}

// Has reports whether the step is in the set.
func (s SetupSteps) Has(step SetupStep) bool {
	return step >= SetupTools && step <= SetupVersion && s.set&(1<<uint(step)) != 0
}

// Empty reports whether the set holds no step.
func (s SetupSteps) Empty() bool { return s.set == 0 }

// List returns the steps of the set in the order in which the script runs
// them.
func (s SetupSteps) List() []SetupStep {
	var steps []SetupStep
	for step := SetupTools; step <= SetupVersion; step++ {
		if s.Has(step) {
			steps = append(steps, step)
		}
	}
	return steps
}

// String returns the numbers of the steps without a separator, for
// example "1234567", and "none" for the empty set.
func (s SetupSteps) String() string {
	if s.Empty() {
		return "none"
	}
	var b strings.Builder
	for _, step := range s.List() {
		b.WriteString(strconv.Itoa(int(step)))
	}
	return b.String()
}

// SetupFacts is what was observed on one server, as far as the pending
// steps of the setup script follow from it. The command "server setup"
// fills it from the items of "server check" (HST-044).
type SetupFacts struct {
	// Tier1 is true when the distribution, its version and the
	// architecture of the server are those of a Tier 1 platform (DST-019).
	Tier1 bool
	// EngineInstalled is true when a Docker Engine is installed, whatever
	// its package source and whether or not it meets the requirements of
	// HST-033.
	EngineInstalled bool
	// ConflictingPackage is true when a package is installed that
	// conflicts with the packages of Docker (HST-045).
	ConflictingPackage bool
	// ToolsInstalled is true when ca-certificates and curl are installed.
	ToolsInstalled bool
	// KeyStored is true when /etc/apt/keyrings/docker.asc exists.
	KeyStored bool
	// SourceWritten is true when a package source for the repository of
	// Docker exists.
	SourceWritten bool
	// GrantAccess is true when the option --grant-docker-access was given.
	GrantAccess bool
	// Account is the effective account on the server (HST-005).
	Account string
	// AccountInGroup is true when the account is a member of the group of
	// the Docker socket.
	AccountInGroup bool
	// DirectoryReady is true when the state directory and its directory
	// of the lock files exist with the access rights of STA-003, on a file
	// system that STA-002 accepts.
	DirectoryReady bool
	// VersionWritten is true when the file VERSION of the state directory
	// names the engine that answers on the server. It is false when no
	// engine answers.
	VersionWritten bool
}

// PendingSetupSteps returns the steps that the setup script for a server
// holds: the steps of HST-047 without those whose result is present
// (HST-045).
//
// The steps that install Docker Engine, 1 to 4, are provided only for a
// Tier 1 platform without a Docker Engine and without a conflicting
// package (HST-046); step 4 is then always pending, and each of the steps
// 1 to 3 is pending unless its result is present. Step 5 is pending only
// with --grant-docker-access, for an account other than root that is not
// yet a member of the group. Step 7 is pending whenever step 4 is: the
// engine that step 4 installs has not answered yet.
func PendingSetupSteps(f SetupFacts) SetupSteps {
	var steps []SetupStep
	installs := f.Tier1 && !f.EngineInstalled && !f.ConflictingPackage
	if installs {
		if !f.ToolsInstalled {
			steps = append(steps, SetupTools)
		}
		if !f.KeyStored {
			steps = append(steps, SetupKey)
		}
		if !f.SourceWritten {
			steps = append(steps, SetupSource)
		}
		steps = append(steps, SetupEngine)
	}
	if f.GrantAccess && f.Account != "" && f.Account != "root" && !f.AccountInGroup {
		steps = append(steps, SetupAccess)
	}
	if !f.DirectoryReady {
		steps = append(steps, SetupDirectory)
	}
	if !f.VersionWritten || installs {
		steps = append(steps, SetupVersion)
	}
	return NewSetupSteps(steps...)
}

// SetupScript returns the setup script that holds the given steps, in
// the order of HST-047. Only the name of starshift and the fingerprint of
// the signing key of Docker are written into it; every other part is a
// constant text of the step. The script for the empty set changes nothing;
// "server setup" prints no script when no step is pending. The name of the
// script is the same for every set of steps, and each set has a text and
// so a digest of its own.
//
// The script is no script of a Directory: an administrator runs it as
// root, or "server setup --apply" sends it to the shell of Shell under
// sudo. It takes no values on standard input.
func SetupScript(steps SetupSteps) Script {
	return Script{name: setupScriptName, text: setupText(steps, setupName, DockerKeyFingerprint)}
}

// setupPart is one part of the setup script that belongs to a step.
type setupPart struct {
	step SetupStep
	// summary is the line of the step in the head of the script.
	summary string
	// text is the function of the step with its comment.
	text string
	// call is the line of the function main that runs the step.
	call string
}

// setupParts returns the parts of the steps in the order of HST-047.
func setupParts() []setupPart {
	return []setupPart{
		{SetupTools, "#   step 1  refreshes the package lists, installs ca-certificates and curl\n", setupStep1, "\tstep_1\n"},
		{SetupKey, "#   step 2  downloads and stores the key that signs the packages of Docker\n", setupStep2, "\tstep_2\n"},
		{SetupSource, "#   step 3  writes the package source of Docker\n", setupStep3, "\tstep_3\n"},
		{SetupEngine, "#   step 4  installs Docker Engine from its repository and verifies it\n", setupStep4, "\tstep_4\n"},
		{SetupAccess, "#   step 5  adds the account to the group of the Docker socket\n", setupStep5, "\tstep_5\n"},
		{SetupDirectory, "#   step 6  creates the state directory /var/lib/starshift\n", setupStep6, "\tstep_6\n"},
		{SetupVersion, "#   step 7  completes the state directory for the engine of the server\n", setupStep7, "\tstep_7\n"},
	}
}

// setupText builds the setup script for the steps. The name is a word of
// lower-case letters and the fingerprint a word of digits and upper-case
// letters; they are the only values of the text, each inside single
// quotes.
func setupText(steps SetupSteps, name, fingerprint string) string {
	has := func(candidates ...SetupStep) bool {
		for _, step := range candidates {
			if steps.Has(step) {
				return true
			}
		}
		return false
	}
	parts := setupParts()

	var b strings.Builder
	b.WriteString(setupTitle)
	if steps.Empty() {
		b.WriteString(setupNoStep)
	} else {
		b.WriteString(setupStepList)
		for _, part := range parts {
			if steps.Has(part.step) {
				b.WriteString(part.summary)
			}
		}
	}
	b.WriteString(setupUsage)
	if has(SetupAccess) {
		b.WriteString(setupUsageAccount)
	}
	b.WriteString(setupRules)
	if has(SetupAccess) {
		b.WriteString(setupRulesMembership)
	} else {
		b.WriteString(setupRulesNoMembership)
	}

	b.WriteString(setupValuesHead)
	b.WriteString("name='" + name + "'\n")
	b.WriteString("key_fingerprint='" + fingerprint + "'\n")
	b.WriteString(setupPrelude)

	// The common parts follow, each only where a pending step uses it.
	if has(SetupAccess) {
		b.WriteString(setupArgument)
	}
	if has(SetupTools, SetupKey, SetupSource, SetupEngine) {
		b.WriteString(setupPlatform)
	}
	if has(SetupTools, SetupEngine) {
		b.WriteString(setupPackages)
	}
	if has(SetupKey) {
		b.WriteString(setupTemporary)
	}
	if has(SetupEngine, SetupVersion) {
		b.WriteString(setupEngine)
	}
	if has(SetupAccess, SetupDirectory) {
		b.WriteString(setupSocketGroup)
	}

	for _, part := range parts {
		if steps.Has(part.step) {
			b.WriteString(part.text)
		}
	}
	b.WriteString(setupMainHead)
	for _, part := range parts {
		if steps.Has(part.step) {
			b.WriteString(part.call)
		}
	}
	b.WriteString(setupMainFoot)
	return b.String()
}
