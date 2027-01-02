package check

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// The identifiers of the items that "server check" evaluates beside the
// findings of the preflight phase (docs/spec/02-servers-and-ssh.md,
// HST-044).
const (
	SSHConnection        = "ssh.connection"
	SSHRootAccount       = "ssh.root_account"
	SSHHostKey           = "ssh.host_key"
	SSHAuthentication    = "ssh.authentication"
	SSHSessions          = "ssh.sessions"
	SSHOutput            = "ssh.output"
	PlatformOS           = "platform.os"
	PlatformArchitecture = "platform.architecture"
	PlatformKernel       = "platform.kernel"
	PlatformResources    = "platform.resources"
	DockerPackage        = "docker.package"
	DockerStorageDriver  = "docker.storage_driver"
	DockerLoggingDriver  = "docker.logging_driver"
	DockerLiveRestore    = "docker.live_restore"
	DockerFirewall       = "docker.firewall_backend"
	DockerStartAtBoot    = "docker.start_at_boot"
	DockerWarnings       = "docker.warnings"
)

// The headings under which "server check" shows its items (HST-043), and
// the heading of the items of the networks.
const (
	HeadingConnection = "Connection"
	HeadingPlatform   = "Platform"
	HeadingDocker     = "Docker"
	HeadingState      = "State"
	HeadingNetwork    = "Network"
	// HeadingIngress is the heading of the findings of the shared ingress
	// (docs/spec/06-ingress.md, ING-048).
	HeadingIngress = "Ingress"
)

// The numbers of sessions of the item ssh.sessions: a server permits the
// sessions that starshift opens at once, and the check asks for two more,
// the places of commands that outlive their sessions (HST-039).
const (
	SessionsNeeded = 8
	SessionsAsked  = 10
)

// Link is what a command knows about its connection to a server.
type Link struct {
	// Host is the address of the server as the configuration names it, and
	// Port its port, zero where the configuration names none.
	Host string
	Port int
	// Account is the account that the configuration names. It is empty
	// where the SSH configuration of the operator determines the account.
	Account string
	// Address is the address to which the client connected. It is empty
	// where the client reported none. IPv6 states its address family.
	Address string
	IPv6    bool
	// Jumps holds the jump servers of the connection in the order in which
	// they are traversed. It is empty for a server that is reached directly.
	Jumps []Jump
	// Client is the version of the OpenSSH client.
	Client string
	// KeyType and KeyFingerprint describe the host key that the client
	// accepted, and KeySource names the trust source that holds it, with
	// the number of its line, from 1. They are empty where the client did
	// not report the key.
	KeyType        string
	KeyFingerprint string
	KeySource      string
	KeyLine        int
	// IdentityFile is the identity file that the server entry names, or
	// empty.
	IdentityFile string
	// Err is the error for which no connection was established, or nil.
	Err *exit.StructuredError
}

// Jump is what a command knows about a jump server of its connection.
type Jump struct {
	// Host is the address of the jump server as the configuration names
	// it. Port and Account are those that the client reported, and zero
	// and empty where it reported none.
	Host    string
	Port    int
	Account string
	// KeyType to KeyLine describe the accepted host key as in Link.
	KeyType        string
	KeyFingerprint string
	KeySource      string
	KeyLine        int
}

// String names the jump server with its port and its account.
func (j Jump) String() string {
	text := j.Host
	if j.Port != 0 {
		text += ", port " + strconv.Itoa(j.Port)
	}
	if j.Account == "" {
		return text + " (the client did not report the account)"
	}
	return text + " as the account " + j.Account
}

// acceptedKey states an accepted host key and its trust source.
func acceptedKey(keyType, fingerprint, source string, line int) string {
	if fingerprint == "" {
		return "the client verified the host key and did not report it"
	}
	key := keyType + " " + fingerprint
	switch {
	case source != "" && line > 0:
		key += ", trusted by " + source + ", line " + strconv.Itoa(line)
	case source != "":
		key += ", trusted by " + source
	}
	return key
}

// Examined is everything that "server check" establishes about one
// server.
type Examined struct {
	// Observed holds what the engine reports and the facts of the server.
	// Asked states that the engine was asked: Observed.Info or
	// Observed.Refused then has a value.
	Observed
	Asked bool
	// Link describes the connection.
	Link Link
	// Sessions is the number of sessions that the server opened at once
	// of SessionsAsked, and SessionsErr the error for which the number is
	// not known, or nil.
	Sessions    int
	SessionsErr error
	// OutputErr is the error of the probe of a session: nil for a session
	// that printed its one line, a *script.OutputError for output of the
	// server's own, and another error where the probe did not run.
	OutputErr error
	// Survey is the survey of the server, and SurveyErr the error of its
	// script, or nil.
	Survey    script.Survey
	SurveyErr error
	// SpaceAsked states that the server was asked for the free space on
	// the file system of the data directory that its engine names. FreeKiB
	// is that space in kibibytes, and SpaceErr the error for which it is
	// not known, or nil.
	SpaceAsked bool
	FreeKiB    int64
	SpaceErr   error
	// Registries holds the registry addresses of the configuration that
	// the engine is asked to contact (IMG-004).
	Registries []string
	// Identity is the finding of the engine identity of the server, which
	// is made over all the servers of an invocation (Identities). The zero
	// value stands for none.
	Identity Finding
}

// Group is the items of one heading for one server.
type Group struct {
	Heading  string
	Findings []Finding
}

// skip returns the finding of an item that was not evaluated because the
// item that it depends on did not pass.
func skip(id, server, dependsOn, expected string) Finding {
	return Finding{ID: id, Result: Skipped, Server: server, Observed: "not checked: the check " + dependsOn + " did not pass", Expected: expected}
}

// warn returns the finding of an item that found a problem of the
// severity warning.
func warn(id, server, observed, expected, remediation string) Finding {
	return Finding{ID: id, Result: Warn, Server: server, Observed: observed, Expected: expected, Remediation: remediation}
}

// unknown returns the finding of an item whose result could not be
// established.
func unknown(id, server, observed, expected, remediation string) Finding {
	return Finding{ID: id, Result: Unknown, Server: server, Observed: observed, Expected: expected, Remediation: remediation}
}

// What the items need, as their findings state it.
const (
	expectedConnection = "a connection through every hop"
	expectedAccount    = "a dedicated account that is not root"
	expectedHostKey    = "a host key that a trust source holds"
	expectedLogin      = "an authentication that succeeds"
	expectedSessions   = "8 sessions open at once on one connection, and 10 so that a command which outlives its session keeps a place"
	expectedOutput     = "a session without a terminal that prints nothing of its own"
	expectedOS         = "Linux; Debian 13, Ubuntu 24.04 LTS and Ubuntu 26.04 LTS are the distributions of Tier 1"
	expectedArch       = "the architecture x86_64 or aarch64"
	expectedBoot       = "the Docker service enabled to start when the server boots"
)

// connectionItem returns the item among ssh.connection, ssh.host_key and
// ssh.authentication that the error of a connection belongs to.
func connectionItem(code exit.Code) string {
	switch code {
	case exit.SSHHostKeyUnknown, exit.SSHHostKeyChanged, exit.SSHHostKeyRevoked:
		return SSHHostKey
	case exit.SSHAuthentication, exit.SSHIdentityUnusable, exit.SSHIdentityConflict, exit.SSHIdentitySecretUnsupported:
		return SSHAuthentication
	default:
		return SSHConnection
	}
}

// tierOne reports whether a distribution and its version are those of a
// Tier 1 platform (docs/spec/17-distribution-and-compatibility.md,
// DST-019).
func tierOne(id, version string) bool {
	switch id + " " + version {
	case "debian 13", "ubuntu 24.04", "ubuntu 26.04":
		return true
	}
	return false
}

// supportedArchitecture reports whether the architecture is one of the
// two that a server may have.
func supportedArchitecture(architecture string) bool {
	return architecture == "x86_64" || architecture == "aarch64"
}

// TierOne reports whether the server of a survey is a Tier 1 platform as
// far as its distribution, its version and its architecture show it.
func TierOne(survey script.Survey) bool {
	return survey.OSType == "Linux" && tierOne(survey.OSID, survey.OSVersion) && supportedArchitecture(survey.Architecture)
}

// Unreached returns the items of a server to which no connection was
// established: the item that the error belongs to fails with the error,
// and every other item is skipped and names it (HST-043; OPR-025).
func Unreached(server string, link Link) []Group {
	failed := connectionItem(link.Err.Code)
	remedy := "correct what the message names, then check the server again"
	if len(link.Err.Next) > 0 {
		remedy = link.Err.Next[0].Action
	}
	observed := link.Err.Message
	if link.Err.Cause != "" {
		observed += ": " + link.Err.Cause
	}
	item := func(id, expected string) Finding {
		if id == failed {
			return fail(id, server, observed, expected, remedy)
		}
		return skip(id, server, failed, expected)
	}
	return []Group{
		{HeadingConnection, []Finding{
			item(SSHConnection, expectedConnection), item(SSHRootAccount, expectedAccount), item(SSHHostKey, expectedHostKey),
			item(SSHAuthentication, expectedLogin), item(SSHSessions, expectedSessions), item(SSHOutput, expectedOutput),
		}},
		{HeadingPlatform, []Finding{
			item(PlatformOS, expectedOS), item(PlatformArchitecture, expectedArch), item(PlatformKernel, "no requirement"),
			item(PlatformTools, "what the fixed scripts need"), item(PlatformResources, "no requirement"),
		}},
		{HeadingDocker, []Finding{item(DockerEngine, "an engine that answers for the account")}},
		{HeadingState, []Finding{item(StateDirectory, "the state directory as server setup prepares it")}},
	}
}

// Items returns the items of HST-044 for one server that was reached,
// under their headings and in the order of the requirement. Every item
// appears once. An item that depends on one that did not pass is skipped.
func Items(e Examined) []Group {
	groups := []Group{
		{HeadingConnection, connectionItems(e)},
		{HeadingPlatform, platformItems(e)},
		{HeadingDocker, dockerItems(e)},
		{HeadingState, []Finding{stateItem(e)}},
	}
	var network []Finding
	if e.Failed == nil && !e.Facts.IPv6 {
		network = append(network, NoIPv6(e.Server))
	}
	// The firewall backend of an engine that answered (NET-032).
	if e.Asked && e.Refused == nil {
		if firewall := Firewall(e.Server, e.Info); firewall != nil {
			network = append(network, *firewall)
		}
	}
	if len(network) > 0 {
		groups = append(groups, Group{HeadingNetwork, network})
	}
	return groups
}

// All returns the findings of the groups in their order.
func All(groups []Group) []Finding {
	var findings []Finding
	for _, group := range groups {
		findings = append(findings, group.Findings...)
	}
	return findings
}

// accountOf returns the account of the session as a finding names it:
// the account that the server states, otherwise the one of the
// configuration.
func accountOf(e Examined) string {
	switch {
	case e.SurveyErr == nil && e.Survey.Account != "":
		return e.Survey.Account
	case e.SurveyErr == nil && e.Survey.EUID == 0:
		return "root"
	}
	return e.Link.Account
}

func connectionItems(e Examined) []Finding {
	server, link := e.Server, e.Link
	var findings []Finding

	family := "IPv4"
	if link.IPv6 {
		family = "IPv6"
	}
	where := "the address " + link.Host
	if link.Address != "" {
		where = "the address " + link.Address + " (" + family + ")"
	}
	if link.Port != 0 {
		where += ", port " + strconv.Itoa(link.Port)
	}
	account := "the account " + link.Account
	if link.Account == "" {
		account = "the account that the SSH configuration determines"
		if name := accountOf(e); name != "" {
			account += ", " + name
		}
	}
	way := "without a jump server"
	if len(link.Jumps) > 0 {
		names := make([]string, 0, len(link.Jumps))
		for _, jump := range link.Jumps {
			names = append(names, jump.String())
		}
		way = "through the jump server " + names[0]
		if len(names) > 1 {
			way = "through the jump servers " + strings.Join(names, ", then ") + ","
		}
	}
	findings = append(findings, pass(SSHConnection, server,
		"connected "+way+" to "+where+" with the OpenSSH client "+link.Client+", as "+account, expectedConnection))

	switch {
	case e.SurveyErr != nil && link.Account == "root":
		findings = append(findings, rootAccount(server))
	case e.SurveyErr != nil:
		findings = append(findings, skip(SSHRootAccount, server, PlatformTools, expectedAccount))
	case e.Survey.EUID == 0:
		findings = append(findings, rootAccount(server))
	default:
		findings = append(findings, pass(SSHRootAccount, server, "the account on the server is "+accountOf(e)+", not root", expectedAccount))
	}

	key := acceptedKey(link.KeyType, link.KeyFingerprint, link.KeySource, link.KeyLine)
	for _, jump := range link.Jumps {
		key += "; the jump server " + jump.Host + ": " + acceptedKey(jump.KeyType, jump.KeyFingerprint, jump.KeySource, jump.KeyLine)
	}
	findings = append(findings, pass(SSHHostKey, server, key, expectedHostKey))

	login := "public key authentication succeeded; the identity used is not reported"
	if link.IdentityFile != "" {
		login = "public key authentication succeeded with the identity file " + link.IdentityFile + " alone; its type and fingerprint are not reported by this version"
	}
	if len(link.Jumps) > 0 {
		login += "; so it did on each jump server of the route"
	}
	findings = append(findings, pass(SSHAuthentication, server, login, expectedLogin))

	limit := "set MaxSessions of the SSH service of the server to " + strconv.Itoa(SessionsAsked) + " or more"
	permitted := "the server permitted " + strconv.Itoa(e.Sessions) + " of " + strconv.Itoa(SessionsAsked) + " sessions on one connection"
	switch {
	case e.SessionsErr != nil:
		findings = append(findings, unknown(SSHSessions, server, "the sessions of "+server+" could not be counted: "+e.SessionsErr.Error(), expectedSessions,
			"check the server again"))
	case e.Sessions < SessionsNeeded:
		findings = append(findings, fail(SSHSessions, server, permitted+", and "+strconv.Itoa(SessionsNeeded)+" are needed", expectedSessions, limit))
	case e.Sessions < SessionsAsked:
		findings = append(findings, warn(SSHSessions, server,
			permitted+": a command that outlives its session keeps a place, and such a server has fewer than two places for them", expectedSessions, limit))
	default:
		findings = append(findings, pass(SSHSessions, server, permitted, expectedSessions))
	}

	var printed *script.OutputError
	switch {
	case e.OutputErr == nil:
		findings = append(findings, pass(SSHOutput, server, "a session without a terminal prints nothing of its own", expectedOutput))
	case errors.As(e.OutputErr, &printed):
		findings = append(findings, fail(SSHOutput, server, "a session of "+server+" without a terminal does not start clean: "+printed.Error(), expectedOutput,
			"remove what prints from the start-up files of the login shell of the account, or print it only when the shell is interactive"))
	default:
		findings = append(findings, unknown(SSHOutput, server, "the probe of a session of "+server+" did not run: "+e.OutputErr.Error(), expectedOutput,
			"check that Bash is installed on the server and that the account may start it, then check the server again"))
	}
	return findings
}

// rootAccount returns the warning for an account that is root.
func rootAccount(server string) Finding {
	return warn(SSHRootAccount, server, "the account on "+server+" is root", expectedAccount,
		"create a dedicated account for deployments on the server and name it under servers."+server+".user")
}

func platformItems(e Examined) []Finding {
	server := e.Server
	if e.Failed != nil || e.SurveyErr != nil {
		cause := e.Failed
		if cause == nil {
			cause = e.SurveyErr
		}
		return []Finding{
			skip(PlatformOS, server, PlatformTools, expectedOS), skip(PlatformArchitecture, server, PlatformTools, expectedArch),
			skip(PlatformKernel, server, PlatformTools, "no requirement"),
			unknown(PlatformTools, server, "a fixed script that reads "+server+" failed: "+cause.Error(),
				"a server that runs the fixed scripts: Bash 4.0 or later, started without output of a start-up file",
				"check the shell of the account on the server and the item "+SSHOutput+", then check the server again"),
			skip(PlatformResources, server, PlatformTools, "no requirement"),
		}
	}
	survey := e.Survey
	var findings []Finding

	name := survey.OSName
	if name == "" {
		name = "a distribution that /etc/os-release does not name"
	}
	described := name + " (distribution " + strconv.Quote(survey.OSID) + ", version " + strconv.Quote(survey.OSVersion) + ")"
	switch {
	case survey.OSType != "Linux":
		findings = append(findings, fail(PlatformOS, server, "the operating system of "+server+" is "+strconv.Quote(survey.OSType)+", not Linux", expectedOS,
			"use a Linux server; no other operating system is supported"))
	case tierOne(survey.OSID, survey.OSVersion):
		findings = append(findings, pass(PlatformOS, server, "Linux, "+described+", a distribution of Tier 1", expectedOS))
	default:
		findings = append(findings, warn(PlatformOS, server,
			"Linux, "+described+": the server is outside Tier 1, which is expected to work and is not tested for releases", expectedOS, ""))
	}

	source := "by the kernel"
	if survey.ArchSource == script.ArchFromShell {
		source = "by the shell, because the kernel is older than 6.1 and does not state it"
	}
	if supportedArchitecture(survey.Architecture) {
		findings = append(findings, pass(PlatformArchitecture, server, survey.Architecture+", "+source, expectedArch))
	} else {
		findings = append(findings, fail(PlatformArchitecture, server,
			"the architecture of "+server+" is "+strconv.Quote(survey.Architecture)+", "+source, expectedArch, "use a server with the architecture x86_64 or aarch64"))
	}
	findings = append(findings, pass(PlatformKernel, server, "kernel "+e.Facts.Kernel, "no requirement"))

	provided := Tools(server, e.Facts)
	var lacking []string
	if !survey.FlockExit {
		lacking = append(lacking, "flock does not accept the option -E")
	}
	if !survey.SyncOperand {
		lacking = append(lacking, "sync does not take a file or a directory as its operand")
	}
	if !survey.StatFormat {
		lacking = append(lacking, "stat does not state the owner, the group and the mode of a path with the options -c and -L and the format %u %g %a %U %G")
	}
	if !survey.DfColumn {
		lacking = append(lacking, "df does not state the free space of a file system with the options -k and --output=avail")
	}
	if !provided.Blocking() && len(lacking) > 0 {
		provided = fail(PlatformTools, server, server+" does not provide what the fixed scripts need: "+strings.Join(lacking, "; "), provided.Expected,
			"install flock of util-linux 2.24 or later and GNU coreutils 8.24 or later on the server")
	} else if !provided.Blocking() {
		provided.Observed += "; flock accepts -E, sync takes an operand, stat and df answer in the form of the fixed scripts, and the command line of the fixed scripts runs under the login shell of the account"
	}
	findings = append(findings, provided, resourcesItem(e))
	return findings
}

// LowSpace is the free space on the file system of the data directory of
// Docker below which the item platform.resources warns, in bytes (HST-044).
const LowSpace = 2 << 30

// resourcesItem returns the item platform.resources: the processors, the
// memory, and the space that is free on the file system that holds the
// data directory of Docker, with a warning below LowSpace. The engine
// names its data directory, so the space is read only where the engine
// answered; a space that the server then does not state is a result that
// could not be established.
func resourcesItem(e Examined) Finding {
	server, survey := e.Server, e.Survey
	expected := "no requirement; a warning where less than " + gibibytes(LowSpace) + " is free on the file system of the data directory of Docker"
	resources := strconv.Itoa(survey.CPUs) + " CPUs, " + gibibytes(survey.MemoryKiB<<10) + " of memory"
	switch {
	case !e.SpaceAsked && (!e.Asked || e.Refused != nil):
		return pass(PlatformResources, server, resources+"; the free space on the file system of the data directory of Docker is not established: no engine answered, and the engine names that directory", expected)
	case !e.SpaceAsked:
		return pass(PlatformResources, server, resources+"; the free space on the file system of the data directory of Docker is not established: the engine did not name that directory", expected)
	case e.SpaceErr != nil:
		return unknown(PlatformResources, server,
			resources+"; the free space on the file system of "+e.Info.DataRoot+", the data directory of Docker on "+server+", could not be read: "+e.SpaceErr.Error(), expected,
			"check that the account may reach the directory and that df of the core utilities is installed on the server, then check the server again")
	}
	free := e.FreeKiB << 10
	resources += ", " + gibibytes(free) + " free on the file system of " + e.Info.DataRoot + ", the data directory of Docker"
	if free < LowSpace {
		return warn(PlatformResources, server, resources+": less than "+gibibytes(LowSpace)+" is free on "+server, expected,
			"free space on that file system of the server or enlarge it; images and stopped containers that nothing uses take most of it")
	}
	return pass(PlatformResources, server, resources, expected)
}

// gibibytes returns a number of bytes in gibibytes with one decimal.
func gibibytes(bytes int64) string {
	tenths := (bytes*10 + (1 << 29)) >> 30
	return strconv.FormatInt(tenths/10, 10) + "." + strconv.FormatInt(tenths%10, 10) + " GiB"
}

// engineItems lists the items of the engine that depend on docker.engine,
// in the order of the requirement, each with what it needs.
func engineItems() [][2]string {
	return [][2]string{
		{DockerLocal, "the engine of the server"},
		{DockerInsecureRegistry, "no insecure registry"},
		{DockerVersion, "Docker Engine " + MinimumEngine + " or later"},
		{DockerMode, "a Docker Engine that does not run in rootless mode"},
		{DockerUserNamespace, "no requirement"},
		{DockerCgroup, "control groups version 2"},
		{DockerSecurity, "the security option " + engine.SecuritySeccompBuiltin},
		{DockerSwarm, "an engine whose swarm mode is inactive"},
		{DockerIdentity, "the recorded engine identity"},
		{DockerPackage, "no requirement"},
		{DockerStorageDriver, "no requirement"},
		{DockerLoggingDriver, "no requirement"},
		{DockerLiveRestore, "no requirement"},
		{DockerFirewall, "no requirement"},
		{DockerStartAtBoot, expectedBoot},
		{DockerWarnings, "no warning of the engine"},
	}
}

func dockerItems(e Examined) []Finding {
	server, info := e.Server, e.Info
	surveyed := e.SurveyErr == nil
	if !e.Asked || e.Refused != nil {
		reached := unreachableEngine(e)
		findings := []Finding{reached}
		for _, item := range engineItems() {
			switch {
			case item[0] == DockerPackage && surveyed:
				findings = append(findings, packageItem(e))
			case item[0] == DockerStartAtBoot && surveyed && e.Survey.EngineProgram:
				// An engine that is installed and does not answer: whether
				// it starts with the server is what matters most then.
				findings = append(findings, bootItem(e))
			default:
				findings = append(findings, skip(item[0], server, DockerEngine, item[1]))
			}
		}
		return findings
	}

	byID := map[string]Finding{}
	for _, finding := range Engine(server, info) {
		byID[finding.ID] = finding
	}
	reached := pass(DockerEngine, server, "Docker Engine "+info.Version+" answers for the account", "an engine that answers for the account")
	if account := accountOf(e); account != "" {
		reached.Observed += "; access to the engine as the account " + account + " is equivalent to root on the server"
	} else {
		reached.Observed += "; access to the engine as this account is equivalent to root on the server"
	}
	findings := []Finding{reached}
	if e.Failed == nil {
		findings = append(findings, Local(server, info, e.Facts))
	} else {
		findings = append(findings, skip(DockerLocal, server, PlatformTools, "the engine of the server"))
	}
	findings = append(findings, Registries(server, info, e.Registries), byID[DockerVersion], byID[DockerMode])

	if remapped, found := byID[DockerUserNamespace]; found {
		findings = append(findings, remapped)
	} else {
		findings = append(findings, pass(DockerUserNamespace, server, "user namespace remapping is not in use", "no requirement"))
	}

	groups := byID[DockerCgroup]
	if !groups.Blocking() {
		groups.Observed += ", control group driver " + strconv.Quote(info.CgroupDriver)
		if info.CgroupDriver != "systemd" {
			groups.Result = Warn
			groups.Observed += ": a server whose engine does not use the systemd driver is outside Tier 1"
			groups.Expected = "control groups version 2; the systemd driver on a Tier 1 server"
		}
	}
	findings = append(findings, groups)

	security := byID[DockerSecurity]
	if !security.Blocking() {
		apparmor := slices.Contains(info.SecurityOptions, engine.SecurityAppArmor)
		selinux := slices.Contains(info.SecurityOptions, engine.SecuritySELinux)
		security.Observed += "; AppArmor " + active(apparmor) + ", SELinux " + active(selinux)
		switch {
		case !apparmor && surveyed && tierOne(e.Survey.OSID, e.Survey.OSVersion):
			security.Result = Warn
			security.Observed += ": Tier 1 requires AppArmor on this distribution, so the server is outside Tier 1"
			security.Remediation = "install and enable AppArmor on the server, then restart Docker Engine; starshift installs no package for it"
		case !apparmor && !selinux:
			security.Result = Warn
			security.Observed += ": containers run without a mandatory access control profile"
			security.Remediation = "enable AppArmor or SELinux on the server, then restart Docker Engine"
		}
	}
	findings = append(findings, security, byID[DockerSwarm])

	if e.Identity.ID != "" {
		findings = append(findings, e.Identity)
	}
	if surveyed {
		findings = append(findings, packageItem(e))
	} else {
		findings = append(findings, skip(DockerPackage, server, PlatformTools, "no requirement"))
	}
	firewall := info.FirewallBackend
	if firewall == "" {
		firewall = "not stated by the engine"
	}
	findings = append(findings,
		pass(DockerStorageDriver, server, info.StorageDriver, "no requirement"),
		pass(DockerLoggingDriver, server, info.LoggingDriver, "no requirement"),
		pass(DockerLiveRestore, server, map[bool]string{true: "enabled", false: "disabled"}[info.LiveRestore], "no requirement"),
		pass(DockerFirewall, server, firewall, "no requirement"),
	)
	if surveyed {
		findings = append(findings, bootItem(e))
	} else {
		findings = append(findings, skip(DockerStartAtBoot, server, PlatformTools, expectedBoot))
	}
	if len(info.Warnings) > 0 {
		findings = append(findings, warn(DockerWarnings, server, "the engine of "+server+" returns: "+strings.Join(info.Warnings, "; "), "no warning of the engine",
			"read each warning; the documentation of Docker Engine states what it means"))
	} else {
		findings = append(findings, pass(DockerWarnings, server, "the engine returns no warning", "no warning of the engine"))
	}
	return findings
}

// active returns the word for a mechanism that is or is not active.
func active(is bool) string {
	if is {
		return "active"
	}
	return "not active"
}

// unreachableEngine returns the finding docker.engine of a server whose
// engine the account cannot reach, stating which of the three causes of
// HST-033 holds as far as the server shows it.
func unreachableEngine(e Examined) Finding {
	server := e.Server
	expected := "an engine that answers on " + script.EngineSocket + " for the account"
	answer := ""
	if e.Refused != nil {
		answer = ": " + e.Refused.Error()
	}
	if e.SurveyErr != nil || e.Failed != nil {
		if e.Refused == nil {
			return skip(DockerEngine, server, PlatformTools, expected)
		}
		return Unreachable(server, e.Refused)
	}
	setUp := "starshift server setup shows the steps that install Docker Engine on a Tier 1 server, and with --apply it runs them"
	switch {
	case !e.Survey.DockerProgram && !e.Survey.EngineProgram && e.Facts.Socket == script.KindMissing:
		return fail(DockerEngine, server, "no Docker Engine is installed on "+server+": the docker program is missing, and "+script.EngineSocket+" does not exist", expected, setUp)
	case !e.Survey.DockerProgram:
		return fail(DockerEngine, server, "the docker program is missing from the search path of the account on "+server+answer, expected,
			"install the command line client of Docker on the server (the package docker-ce-cli); it relays the requests to the engine")
	case e.Facts.Socket != script.KindSocket:
		return fail(DockerEngine, server, "the engine of "+server+" does not answer: "+script.EngineSocket+" is no socket ("+e.Facts.Socket+")"+answer, expected,
			"start Docker Engine on the server, for example with: systemctl start docker.service; starshift neither starts nor enables the service")
	case !e.Survey.SocketAccess:
		return fail(DockerEngine, server, "the account may not use the socket "+script.EngineSocket+" of "+server+answer, expected,
			"add the account to the group of the Docker socket: starshift server setup --grant-docker-access shows the step; it grants access equivalent to root")
	}
	return fail(DockerEngine, server, "the engine of "+server+" does not answer on its socket"+answer, expected,
		"check on the server that Docker Engine runs, for example with: systemctl status docker.service")
}

// packageItem returns the item docker.package: the package that the
// engine was installed from, and its source.
func packageItem(e Examined) Finding {
	server, survey := e.Server, e.Survey
	if !survey.Dpkg {
		return pass(DockerPackage, server, "the server has no package database of dpkg: the package of the engine is not reported", "no requirement")
	}
	source := "no package source names the repository of Docker"
	if survey.SourceWritten {
		source = "a package source names the repository of Docker (download.docker.com)"
	}
	for _, known := range [][2]string{
		{"docker-ce", "the package of the repository of Docker"},
		{"docker.io", "the package of the distribution"},
		{"moby-engine", "a package of the Moby project"},
	} {
		if version, installed := survey.Packages[known[0]]; installed {
			return pass(DockerPackage, server, known[0]+" "+version+", "+known[1]+"; "+source, "no requirement")
		}
	}
	return pass(DockerPackage, server, "no package of dpkg holds a Docker Engine; "+source, "no requirement")
}

// bootItem returns the item docker.start_at_boot.
func bootItem(e Examined) Finding {
	server, survey := e.Server, e.Survey
	enable := "enable the service on the server as its administrator: systemctl enable docker.service; starshift does not enable it"
	switch {
	case survey.StartAtBoot && survey.Systemd:
		return pass(DockerStartAtBoot, server, "docker.service is enabled for the start of the server", expectedBoot)
	case survey.Systemd:
		return warn(DockerStartAtBoot, server, "docker.service is not enabled on "+server+": containers do not start after a reboot until the engine is started", expectedBoot, enable)
	case survey.StartAtBoot:
		return warn(DockerStartAtBoot, server, "docker.service is enabled, and "+server+" does not run systemd: whether the engine starts when the server boots is not established", expectedBoot,
			"make sure that the init system of the server starts Docker Engine")
	}
	return warn(DockerStartAtBoot, server, server+" does not run systemd, and docker.service is not enabled: whether the engine starts when the server boots is not established", expectedBoot,
		"make sure that the init system of the server starts Docker Engine")
}

// stateItem returns the item state.directory. Beside what State checks,
// which holds the owner, the group and the mode of the state directory
// and of its directory of the lock files (STA-003), it looks at whether
// the account may use the directory of the lock files.
func stateItem(e Examined) Finding {
	server := e.Server
	expected := "the state directory as server setup prepares it"
	switch {
	case e.Failed != nil:
		return skip(StateDirectory, server, PlatformTools, expected)
	case !e.Asked || e.Refused != nil:
		return skip(StateDirectory, server, DockerEngine, expected)
	}
	finding := State(server, e.Facts, e.Version, e.Info.ID)
	if finding.Blocking() || e.SurveyErr != nil || !e.Survey.Locks {
		return finding
	}
	if !e.Survey.LocksUsable {
		failed := fail(StateDirectory, server,
			"the directory of the lock files of the state directory on "+server+" has the owner root, the group of the Docker socket and the mode "+StateMode+
				", and the account may not read, write and search it: the account is no member of that group in this session",
			finding.Expected, "add the account to the group of the Docker socket: starshift server setup --grant-docker-access shows the step; it grants access equivalent to root")
		failed.Condition = ConditionUnusable
		return failed
	}
	finding.Observed += "; the account may use both"
	return finding
}

// DirectoryReady reports whether the state directory and its directory
// of the lock files exist as step 6 of the setup script leaves them
// (HST-047): both are directories with the owner root, the group of the
// Docker socket and the mode 2770, which the account may use, on a file
// system that STA-002 accepts. Where it reports false for a directory
// that exists, step 6 is pending and corrects the rights.
func DirectoryReady(facts script.Facts, survey script.Survey) bool {
	return DirectoryWritable(facts, survey) && RightsMet(facts)
}

// DirectoryWritable reports whether the state directory and its
// directory of the lock files exist on a local file system and the
// account may write to both, whatever their owner, their group and their
// mode. "server setup --apply" appends its audit entries on such a server
// (HST-048; docs/spec/05-state-locking-and-recovery.md, STA-025).
func DirectoryWritable(facts script.Facts, survey script.Survey) bool {
	return facts.State == script.KindDirectory && facts.Usable && !networked(facts.FileSystem) &&
		facts.Locks && survey.Locks && survey.LocksUsable
}

// FoundRights states, for a state directory that exists with another
// owner, another group or another mode than STA-003 names, what was
// found, so that "server setup" never adopts or corrects such a directory
// without saying so. Where the server has no socket of an engine yet, the
// group is not compared. It returns the empty string for a state
// directory that does not exist, whose rights are met or whose rights
// were not read.
func FoundRights(facts script.Facts) string {
	if facts.State != script.KindDirectory || !facts.StateRights.Read {
		return ""
	}
	found := differing("its", facts.StateRights, facts.SocketRights)
	if facts.Locks && facts.LockRights.Read {
		found = append(found, differing("the directory of its lock files: its", facts.LockRights, facts.SocketRights)...)
	}
	return strings.Join(found, "; ")
}

// conflicting names the packages that conflict with the packages of
// Docker (HST-045).
func conflicting() []string {
	return []string{"docker.io", "docker-compose", "docker-doc", "podman-docker", "containerd", "runc"}
}

// Conflicts returns the installed packages of a survey that conflict with
// the packages of Docker, in the order of HST-045.
func Conflicts(survey script.Survey) []string {
	var found []string
	for _, name := range conflicting() {
		if _, installed := survey.Packages[name]; installed {
			found = append(found, name)
		}
	}
	return found
}

// EngineInstalled reports whether a Docker Engine is installed on the
// server of an examination, whatever its package source and whether or
// not it meets the requirements: the engine answered, a program or a
// package of it is installed, or its socket exists.
func EngineInstalled(e Examined) bool {
	if e.Asked && e.Refused == nil {
		return true
	}
	survey := e.Survey
	for _, name := range []string{"docker-ce", "docker.io", "moby-engine"} {
		if _, installed := survey.Packages[name]; installed {
			return true
		}
	}
	return survey.EngineProgram || survey.DockerProgram || e.Facts.Socket != script.KindMissing
}

// SetupFacts returns what the pending steps of the setup script follow
// from, for the server of an examination that read its facts and its
// survey (HST-045 to HST-047). grant states that the option
// --grant-docker-access was given.
func SetupFacts(e Examined, grant bool) script.SetupFacts {
	survey := e.Survey
	_, certificates := survey.Packages["ca-certificates"]
	_, curl := survey.Packages["curl"]
	// The file VERSION is looked at apart from the rights of the directory
	// that holds it: a directory whose rights step 6 corrects can hold a
	// file that step 7 has no reason to write again.
	written := false
	if e.Asked && e.Refused == nil && e.Facts.State == script.KindDirectory {
		written = !completed(e.Server, e.Version, e.Info.ID).Blocking()
	}
	return script.SetupFacts{
		Tier1:              TierOne(survey) && survey.Dpkg,
		EngineInstalled:    EngineInstalled(e),
		ConflictingPackage: len(Conflicts(survey)) > 0,
		ToolsInstalled:     certificates && curl,
		KeyStored:          survey.KeyStored,
		SourceWritten:      survey.SourceWritten,
		GrantAccess:        grant,
		Account:            accountOf(e),
		AccountInGroup:     survey.SocketAccess || survey.GroupMember || survey.EUID == 0,
		DirectoryReady:     DirectoryReady(e.Facts, survey),
		VersionWritten:     written,
	}
}

// Uncovered returns the blocking findings of a server that no pending
// step of the setup script supplies (HST-045): something is missing for
// which "server setup" provides no step. The steps that install Docker
// Engine supply every item of the engine and of the state directory, the
// step that grants access the item docker.engine, and the steps of the
// state directory its item.
func Uncovered(findings []Finding, pending script.SetupSteps) []Finding {
	var left []Finding
	for _, finding := range Blockers(findings) {
		ofEngine := strings.HasPrefix(finding.ID, "docker.") || strings.HasPrefix(finding.ID, "state.")
		switch {
		case pending.Has(script.SetupEngine) && ofEngine:
		case pending.Has(script.SetupAccess) && (finding.ID == DockerEngine || finding.ID == StateDirectory):
		case (pending.Has(script.SetupDirectory) || pending.Has(script.SetupVersion)) && finding.ID == StateDirectory:
		default:
			left = append(left, finding)
		}
	}
	return left
}
