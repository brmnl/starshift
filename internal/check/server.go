package check

import (
	"errors"
	"io/fs"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// MinimumEngine is the lowest version of Docker Engine that a server may
// run (docs/spec/02-servers-and-ssh.md, HST-033).
const MinimumEngine = "29.8.2"

// setup is the remedy of a server that is not set up.
const setup = "set the server up: starshift server setup shows the steps, and with --apply it runs them"

// version returns the three numbers of a version of Docker Engine. A
// version may carry a suffix after its numbers, such as "-rc.1", which is
// not looked at. It reports false for a text that does not begin with
// three numbers.
func version(text string) ([3]int, bool) {
	var numbers [3]int
	rest := text
	for i := range numbers {
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		number, err := strconv.Atoi(rest[:digits])
		if digits == 0 || digits > 6 || err != nil {
			return numbers, false
		}
		numbers[i], rest = number, rest[digits:]
		if i < len(numbers)-1 {
			if !strings.HasPrefix(rest, ".") {
				return numbers, false
			}
			rest = rest[1:]
		}
	}
	return numbers, true
}

// Engine checks the Docker Engine of a server against the requirements
// of HST-033, from what the engine reports about itself. It returns one
// finding for each requirement that it looks at: the version, the mode,
// the control groups, the seccomp support, the swarm state and the
// remapping of user namespaces.
//
// The engine is Docker Engine when the answer to the request for its
// version lists the component that a Docker Engine lists for itself
// (F-960). An engine that lists another component, or none, is refused:
// another engine with a compatible API is not supported.
func Engine(server string, info engine.Info) []Finding {
	var findings []Finding

	wanted := "Docker Engine " + MinimumEngine + " or later"
	found, readable := version(info.Version)
	minimum, _ := version(MinimumEngine)
	switch {
	case !readable:
		findings = append(findings, Finding{
			ID: DockerVersion, Result: Unknown, Server: server,
			Observed:    "the engine of " + server + " reports the version " + strconv.Quote(info.Version) + ", which is not understood",
			Expected:    wanted,
			Remediation: "install Docker Engine " + MinimumEngine + " or later on the server",
		})
	case slices.Compare(found[:], minimum[:]) < 0:
		findings = append(findings, fail(DockerVersion, server,
			server+" runs Docker Engine "+info.Version+", and "+MinimumEngine+" or later is needed", wanted,
			"upgrade Docker Engine on the server to "+MinimumEngine+" or later; no older version is accepted"))
	default:
		findings = append(findings, pass(DockerVersion, server, "Docker Engine "+info.Version, wanted))
	}

	product := "a Docker Engine that does not run in rootless mode"
	switch {
	case !slices.Contains(info.Components, engine.ComponentEngine):
		found := "an engine that states no components"
		switch {
		case info.Platform != "" && len(info.Components) > 0:
			found = "the engine " + strconv.Quote(info.Platform) + " with the components " + strconv.Quote(strings.Join(info.Components, ", "))
		case info.Platform != "":
			found = "the engine " + strconv.Quote(info.Platform)
		case len(info.Components) > 0:
			found = "an engine with the components " + strconv.Quote(strings.Join(info.Components, ", "))
		}
		findings = append(findings, fail(DockerMode, server,
			"the engine that answers for "+server+" does not name itself as Docker Engine: it is "+found+", and Docker Engine lists the component "+strconv.Quote(engine.ComponentEngine),
			product, "install Docker Engine on the server; another engine with a compatible API is not supported"))
	case slices.Contains(info.SecurityOptions, engine.SecurityRootless):
		findings = append(findings, fail(DockerMode, server,
			"the engine of "+server+" runs in rootless mode", product,
			"run Docker Engine as the system service of the server; rootless mode is not supported"))
	default:
		findings = append(findings, pass(DockerMode, server, "Docker Engine, not in rootless mode", product))
	}

	if info.CgroupVersion != "2" {
		findings = append(findings, fail(DockerCgroup, server,
			server+" uses control groups version "+strconv.Quote(info.CgroupVersion), "control groups version 2",
			"start the server with the unified control group hierarchy (version 2)"))
	} else {
		findings = append(findings, pass(DockerCgroup, server, "control groups version 2", "control groups version 2"))
	}

	if !slices.Contains(info.SecurityOptions, engine.SecuritySeccompBuiltin) {
		findings = append(findings, fail(DockerSecurity, server,
			"the engine of "+server+" does not list the security option "+engine.SecuritySeccompBuiltin+": its built-in seccomp support is not active",
			"the security option "+engine.SecuritySeccompBuiltin,
			"remove the seccomp profile setting from the configuration of the Docker daemon, so that the built-in profile applies"))
	} else {
		findings = append(findings, pass(DockerSecurity, server, "the built-in seccomp profile is active", "the security option "+engine.SecuritySeccompBuiltin))
	}

	if info.Swarm != engine.SwarmInactive {
		findings = append(findings, fail(DockerSwarm, server,
			"the engine of "+server+" is part of a swarm (node state "+strconv.Quote(info.Swarm)+")", "an engine whose swarm mode is inactive",
			"leave the swarm on the server; starshift does not deploy to an engine in swarm mode"))
	} else {
		findings = append(findings, pass(DockerSwarm, server, "swarm mode is inactive", "an engine whose swarm mode is inactive"))
	}

	if slices.Contains(info.SecurityOptions, engine.SecurityUserNamespace) {
		findings = append(findings, Finding{
			ID: DockerUserNamespace, Result: Warn, Server: server,
			Observed: "the engine of " + server + " remaps user namespaces; this arrangement is not tested",
			Expected: "no requirement: such an engine is accepted",
		})
	}
	return findings
}

// Unreachable returns the finding of a server whose engine did not
// answer the request for its properties (HST-033, first row). cause is
// the error of the request.
func Unreachable(server string, cause error) Finding {
	return fail(DockerEngine, server,
		"the account cannot reach the Docker Engine of "+server+": "+cause.Error(),
		"an engine that answers on "+script.EngineSocket+" for the account",
		"check on the server that the docker program is installed, that the engine runs and that the account is a member of the group of the Docker socket; starshift server check reports which of them fails")
}

// Local checks that the engine that answers is the engine of the server
// (HST-032): the socket of the engine is a Unix socket, and the host name
// and the kernel release that the engine reports are those of the server.
func Local(server string, info engine.Info, facts script.Facts) Finding {
	expected := script.EngineSocket + " is a Unix socket, and the engine reports the host name and the kernel release of the server"
	remedy := "make the docker program of the account on the server reach the engine of that server on " + script.EngineSocket + ", without a relay to another machine"
	switch {
	case facts.Socket != script.KindSocket:
		return fail(DockerLocal, server, script.EngineSocket+" on "+server+" is no Unix socket ("+facts.Socket+")", expected, remedy)
	case info.Name != facts.Host:
		return fail(DockerLocal, server,
			"the engine that answers for "+server+" reports the host name "+strconv.Quote(info.Name)+", and the server has the host name "+strconv.Quote(facts.Host), expected, remedy)
	case info.Kernel != facts.Kernel:
		return fail(DockerLocal, server,
			"the engine that answers for "+server+" reports the kernel release "+strconv.Quote(info.Kernel)+", and the server runs "+strconv.Quote(facts.Kernel), expected, remedy)
	}
	return pass(DockerLocal, server, "the engine that answers is the engine of the server", expected)
}

// Tools checks what a server provides to the fixed scripts (HST-037):
// Bash 4.0 or later and the utilities that the scripts start.
func Tools(server string, facts script.Facts) Finding {
	expected := "Bash 4.0 or later, flock of util-linux, env, chmod, date, df, head, mkdir, mv, rm, sha256sum, stat, sync, tail and wc"
	var lacking []string
	if facts.BashMajor < 4 {
		lacking = append(lacking, "Bash "+strconv.Itoa(facts.BashMajor)+"."+strconv.Itoa(facts.BashMinor)+" is older than 4.0")
	}
	if len(facts.MissingTools) > 0 {
		lacking = append(lacking, "missing: "+strings.Join(facts.MissingTools, ", "))
	}
	if len(lacking) > 0 {
		return fail(PlatformTools, server, server+" does not provide what the fixed scripts need: "+strings.Join(lacking, "; "), expected,
			"install the named programs on the server; Bash 4.0 and GNU coreutils 8.24 are the versions needed")
	}
	return pass(PlatformTools, server, "Bash "+strconv.Itoa(facts.BashMajor)+"."+strconv.Itoa(facts.BashMinor)+" and every utility", expected)
}

// VersionFile is what the reading of the file VERSION of a state
// directory gave.
type VersionFile struct {
	// Content is the content of the file.
	Content []byte
	// Err is the error of the reading, or nil. An error that wraps
	// fs.ErrNotExist states that the file is missing.
	Err error
}

// networked reports whether a type of file system is one over a network
// or one in user space, on which the kernel locks of the state directory
// behave in another way (STA-002).
func networked(kind string) bool {
	for _, prefix := range []string{"nfs", "cifs", "smb", "fuse", "9p", "ceph", "gluster", "lustre", "afs", "ocfs2", "gfs", "beegfs", "sshfs", "davfs"} {
		if strings.HasPrefix(kind, prefix) {
			return true
		}
	}
	return false
}

// StateMode is the mode of the state directory and of its directory of
// the lock files in octal form, as stat prints it
// (docs/spec/05-state-locking-and-recovery.md, STA-003).
const StateMode = "2770"

// expectedState is what the checks of the state directory need.
const expectedState = "the state directory " + state.Dir + " as server setup prepares it for the engine of the server"

// stateFinding returns a failed finding of the state directory with its
// narrower condition.
func stateFinding(server, condition, observed, remediation string) Finding {
	f := fail(StateDirectory, server, observed, expectedState, remediation)
	f.Condition = condition
	return f
}

// differing returns what the rights of a directory of the state
// directory differ in from STA-003: the owner root, the group of the
// Docker socket and the mode 2770. what names the directory in a phrase,
// such as "its". It returns nothing for rights that meet the requirement.
// Where the rights of the socket were not read, the group is not
// compared; a caller that needs the group met asks for them first.
func differing(what string, found, socket script.Rights) []string {
	var differs []string
	if found.UID != 0 {
		differs = append(differs, what+" owner is "+found.Owner()+", not root")
	}
	if socket.Read && found.GID != socket.GID {
		differs = append(differs, what+" group is "+found.OwningGroup()+", not the group of the Docker socket, "+socket.OwningGroup())
	}
	if found.Mode != StateMode {
		differs = append(differs, what+" mode is "+found.Mode+", not "+StateMode)
	}
	return differs
}

// RightsMet reports whether the state directory and its directory of the
// lock files carry the access rights of STA-003, as the facts of the
// server state them: both are owned by root, carry the group of the
// Docker socket and have the mode 2770. Rights that could not be read
// are not met.
func RightsMet(facts script.Facts) bool {
	rights, locks, socket := facts.StateRights, facts.LockRights, facts.SocketRights
	return rights.Read && locks.Read && socket.Read && len(differing("", rights, socket)) == 0 && len(differing("", locks, socket)) == 0
}

// directory checks the state directory of a server as step 6 of the
// setup script leaves it (STA-002, STA-003): a directory and no symbolic
// link, with the owner root, the group of the Docker socket and the mode
// 2770, that the account can use, on a local file system, with its
// directory of the lock files, which carries the same rights. It returns
// the finding of the first condition that is not met, and false where
// every condition is met.
//
// The check fails closed: rights that the server did not state are a
// finding whose result is not established, never a pass.
func directory(server string, facts script.Facts) (Finding, bool) {
	needed := "needed are the owner root, the group of the Docker socket and the mode " + StateMode + ", for the state directory and for its directory of the lock files"
	repair := "starshift server setup shows the step that gives " + state.Dir + " and its directory of the lock files the owner root, the group of the Docker socket and the mode " + StateMode + ", and with --apply it runs the step"
	unread := func(what string) (Finding, bool) {
		return Finding{
			ID: StateDirectory, Result: Unknown, Server: server, Condition: ConditionNotRead,
			Observed:    "the owner, the group and the mode of " + what + " on " + server + " could not be read with stat; " + needed,
			Expected:    expectedState,
			Remediation: "check that stat of the core utilities is installed on the server and that the account may reach the path, then check the server with starshift server check",
		}, true
	}
	switch {
	case facts.State == script.KindMissing:
		return stateFinding(server, ConditionMissing, "the state directory "+state.Dir+" does not exist on "+server, setup), true
	case facts.State != script.KindDirectory:
		return stateFinding(server, ConditionUnusable, "the state directory "+state.Dir+" on "+server+" is no directory ("+facts.State+")",
			"look at "+state.Dir+" on the server: it must be a directory and no symbolic link; then "+setup), true
	case !facts.StateRights.Read:
		return unread("the state directory " + state.Dir)
	case !facts.SocketRights.Read:
		return unread("the socket " + script.EngineSocket + ", whose group the state directory carries,")
	case facts.Locks && !facts.LockRights.Read:
		return unread("the directory of the lock files of the state directory " + state.Dir)
	}
	var found []string
	if !facts.Usable {
		found = append(found, "the account may not read, write and search it")
	}
	found = append(found, differing("its", facts.StateRights, facts.SocketRights)...)
	if facts.Locks {
		found = append(found, differing("the directory of its lock files: its", facts.LockRights, facts.SocketRights)...)
	}
	switch {
	case len(found) > 0:
		return stateFinding(server, ConditionUnusable,
			"the state directory "+state.Dir+" on "+server+" has not its access rights: "+strings.Join(found, "; ")+"; "+needed, repair), true
	case networked(facts.FileSystem):
		return stateFinding(server, ConditionUnusable,
			"the state directory "+state.Dir+" on "+server+" lies on the file system "+facts.FileSystem+", which is no local file system",
			"place "+state.Dir+" on a local file system; ext4, XFS and Btrfs are supported"), true
	case !facts.Locks:
		return stateFinding(server, ConditionMissing, "server setup has not completed the state directory "+state.Dir+" on "+server, setup), true
	}
	return Finding{}, false
}

// State checks the state directory of a server (STA-002, STA-003,
// HST-037): it is a directory on a local file system that the account can
// use, it and its directory of the lock files have the owner root, the
// group of the Docker socket and the mode 2770, and server setup has
// completed it for the engine that answers, in a format that this version
// reads. engineID is the identity of the engine that answers.
//
// The owner, the group and the mode are those that the stat of the server
// states. A directory with another owner, another group or another mode
// is refused, also where the account can use it: a state directory that
// others may write is never adopted.
func State(server string, facts script.Facts, file VersionFile, engineID string) Finding {
	if finding, found := directory(server, facts); found {
		return finding
	}
	finding := completed(server, file, engineID)
	if finding.Result == Pass {
		finding.Observed += "; it and its directory of the lock files have the owner root, the group of the Docker socket, " +
			facts.SocketRights.OwningGroup() + ", and the mode " + StateMode
	}
	return finding
}

// completed checks that server setup has completed the state directory of
// a server for the engine that answers: its file VERSION names that
// engine, in a format that this version reads. It looks at the file alone,
// not at the directory that holds it.
func completed(server string, file VersionFile, engineID string) Finding {
	expected := expectedState
	finding := func(condition, observed, remediation string) Finding {
		return stateFinding(server, condition, observed, remediation)
	}
	switch {
	case errors.Is(file.Err, fs.ErrNotExist):
		return finding(ConditionMissing, "server setup has not completed the state directory "+state.Dir+" on "+server, setup)
	case file.Err != nil:
		return Finding{
			ID: StateDirectory, Result: Unknown, Server: server, Condition: ConditionNotRead,
			Observed:    "the file " + state.VersionFile + " of the state directory of " + server + " could not be read: " + file.Err.Error(),
			Expected:    expected,
			Remediation: "check the server with starshift server check, then run the command again",
		}
	}
	held, err := state.DecodeVersion(state.VersionFile, file.Content)
	var unsupported *state.UnsupportedFormatError
	switch {
	case errors.As(err, &unsupported):
		refusal := unsupported.Refusal(server)
		remedy := "use a version of starshift that reads the format of the state directory"
		if len(refusal.Next) > 0 {
			remedy = refusal.Next[0].Action
		}
		return finding(ConditionUnsupported, refusal.Message, remedy)
	case err != nil:
		return finding(ConditionUnreadable,
			"the file "+state.VersionFile+" of the state directory of "+server+" cannot be read: "+err.Error(),
			"the file is never repaired silently: "+setup)
	case held.EngineID != engineID:
		return finding(ConditionOtherEngine,
			"the state directory of "+server+" was set up for the Docker Engine "+held.EngineID+", and the engine that answers is "+engineID,
			"starshift server setup repairs the state directory for the engine that answers, after a confirmation")
	}
	return pass(StateDirectory, server, "the state directory is set up for the engine "+engineID, expected)
}

// loopback reports whether the host of a registry address is a loopback
// address: localhost, an address of 127.0.0.0/8 or ::1.
func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && address.IsLoopback()
}

// hostOf returns the host of a registry address, without its port.
func hostOf(address string) string {
	if strings.HasPrefix(address, "[") {
		if end := strings.Index(address, "]"); end > 0 {
			return address[1:end]
		}
	}
	if host, _, found := strings.Cut(address, ":"); found && !strings.Contains(host, ":") && strings.Count(address, ":") == 1 {
		return host
	}
	return address
}

// Registries checks that the engine of a server lists none of the given
// registries as insecure (docs/spec/03-build-and-images.md, IMG-004).
// registries holds the registry addresses of the configuration that the
// engine is asked to contact, each with its port where it has one. A
// registry on a loopback address is exempt. It returns one finding: a
// failed one names every registry that the engine lists.
//
// A registry is found by its address as the engine lists it, and, where
// its host is an address, by the address ranges that the engine lists.
// A host name is not resolved here: the engine resolves it on the server.
func Registries(server string, info engine.Info, registries []string) Finding {
	expected := "an engine that verifies the certificate of every registry of the configuration"
	var listed []string
	for _, registry := range registries {
		host := hostOf(registry)
		if loopback(host) {
			continue
		}
		for _, entry := range info.InsecureRegistries {
			if strings.EqualFold(entry, registry) || strings.EqualFold(entry, host) {
				listed = append(listed, registry+" (entry "+entry+")")
				break
			}
			prefix, isRange := netip.ParsePrefix(entry)
			address, isAddress := netip.ParseAddr(host)
			if isRange == nil && isAddress == nil && prefix.Contains(address) {
				listed = append(listed, registry+" (entry "+entry+")")
				break
			}
		}
	}
	if len(listed) > 0 {
		return fail(DockerInsecureRegistry, server,
			"the Docker Engine of "+server+" lists as insecure: "+strings.Join(listed, ", ")+" (insecure-registries of the daemon settings)", expected,
			"remove the entry from insecure-registries in the settings of the Docker daemon of the server, or use another registry; no option overrides this check")
	}
	return pass(DockerInsecureRegistry, server, "the engine lists no registry of the configuration as insecure", expected)
}

// Engines is one server with the identity of its engine, for the check of
// the engine identities (HST-034, HST-035).
type Engines struct {
	// Server is the name of the server, and Address the address under
	// which the invocation reaches it.
	Server  string
	Address string
	// Route names the jump servers through which the invocation reaches the
	// server. It is empty for a server that is reached directly.
	Route string
	// ID is the identity that the engine of the server reports.
	ID string
}

// Identities checks the engine identities of the servers that one
// invocation contacts. recorded holds the identity that the project
// records for a server of the environment, by the name of the server.
//
// It returns the findings, and the servers whose identity the caller
// records: those without a record whose identity no other contacted
// server reports. A server whose record names another identity has the
// finding docker.identity (HST-034), and so have two or more servers that
// report one identity (HST-035).
func Identities(servers []Engines, recorded map[string]string) (findings []Finding, record map[string]string) {
	record = map[string]string{}
	expected := "one engine identity for each server, equal to the one that .starshift/engines records"
	holders := map[string][]Engines{}
	for _, server := range servers {
		holders[server.ID] = append(holders[server.ID], server)
	}
	shared := map[string]bool{}
	for _, server := range servers {
		others := holders[server.ID]
		known, found := recorded[server.Server]
		switch {
		case len(others) > 1 && shared[server.ID]:
			// The finding of the identity names every server that reports
			// it, and is stated once.
		case len(others) > 1:
			shared[server.ID] = true
			var names []string
			for _, other := range others {
				at := other.Address
				if other.Route != "" {
					at += ", through " + other.Route
				}
				names = append(names, other.Server+" ("+at+")")
			}
			findings = append(findings, fail(DockerIdentity, server.Server,
				"the servers "+strings.Join(names, ", ")+" report the same engine identity "+server.ID+
					": either two entries of the inventory reach one server, or the servers were created from one machine image and share the identity that the engine keeps in its data directory",
				expected,
				"correct the inventory, or give each server an engine identity of its own; starshift does not change the identity of an engine"))
		case found && known != server.ID:
			findings = append(findings, fail(DockerIdentity, server.Server,
				"the engine of "+server.Server+" reports the identity "+server.ID+", and .starshift/engines records "+known,
				expected,
				"if the engine of the server was replaced on purpose, record the new identity with starshift server trust --replace --servers "+server.Server))
		case !found:
			record[server.Server] = server.ID
			findings = append(findings, pass(DockerIdentity, server.Server, "the engine identity "+server.ID+" is recorded with this run", expected))
		default:
			findings = append(findings, pass(DockerIdentity, server.Server, "the engine identity "+server.ID+" equals the record", expected))
		}
	}
	return findings, record
}
