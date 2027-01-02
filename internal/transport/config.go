package transport

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// DefaultConnectTimeout limits the connection to each hop when the
	// option --connect-timeout is not given.
	DefaultConnectTimeout = 15 * time.Second
	// The range of the option --connect-timeout, and how it is written.
	minConnectTimeout = time.Second
	maxConnectTimeout = 5 * time.Minute
	connectTimeoutMin = "1s"
	connectTimeoutMax = "5m"

	// DefaultConnectParallel is the number of connections that are
	// established at the same time when the option --connect-parallel is
	// not given.
	DefaultConnectParallel = 8
	// The range of the option --connect-parallel.
	minConnectParallel = 1
	maxConnectParallel = 64

	// The keep-alive settings: a connection counts as lost after three
	// unanswered keep-alives, which is 45 seconds.
	keepAliveInterval = 15
	keepAliveCountMax = 3

	// configurationName begins the name of every generated file in the
	// runtime directory. The name of the server follows after a full
	// stop: a server name holds lower-case letters, digits and hyphens
	// only.
	configurationName = "ssh_config"

	// The files that the operator profile includes. OpenSSH resolves "~"
	// to the home directory of the user that runs it.
	userConfiguration   = "~/.ssh/config"
	systemConfiguration = "/etc/ssh/ssh_config"

	// optionConnectTimeout is the option whose value depends on the hop
	// behind jump servers.
	optionConnectTimeout = "ConnectTimeout"

	indent = "    "
)

// Settings holds what an invocation decides for all its connections.
type Settings struct {
	// Profile is the SSH profile in use.
	Profile Profile
	// Interactive states that a terminal is attached and that interaction
	// is not disabled, so that the client may ask for a passphrase or for
	// the touch of a hardware key. Without it the client runs in batch
	// mode and asks no question.
	Interactive bool
	// ConnectTimeout limits the connection to each hop. Zero stands for
	// DefaultConnectTimeout; another value lies between 1s and 5m.
	ConnectTimeout time.Duration
	// UserConfiguration states that the file ~/.ssh/config of the operator
	// exists. It has an effect with the operator profile only.
	UserConfiguration bool
	// ConnectParallel is the number of connections that are established
	// at the same time, over all servers. Zero stands for
	// DefaultConnectParallel; another value lies between 1 and 64.
	ConnectParallel int
	// Timeout is the value of the option --timeout, the limit for the work
	// of the invocation. Zero means that no limit was given. The caller
	// ends the context of its calls when the limit is reached; the
	// transport names the limit in the error that it then reports.
	Timeout time.Duration
}

// UserConfigurationExists reports whether the SSH configuration of the
// operator exists: the file .ssh/config in the given home directory.
// OpenSSH takes the home directory from the account of the user and not
// from the variable HOME, so the caller passes that directory. The file
// is not read.
func UserConfigurationExists(home string) (bool, error) {
	if !filepath.IsAbs(home) {
		return false, errors.New("transport: the home directory is not an absolute path")
	}
	_, err := os.Stat(filepath.Join(home, ".ssh", "config"))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("looking for the SSH configuration of the operator: %w", err)
	}
}

// validate checks the settings.
func (s Settings) validate() error {
	if !s.Profile.valid() {
		return errors.New("transport: the settings name no SSH profile")
	}
	if s.ConnectTimeout != 0 && (s.ConnectTimeout < minConnectTimeout || s.ConnectTimeout > maxConnectTimeout) {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageInvalidValue,
			Message:  fmt.Sprintf("--connect-timeout accepts a duration from %s to %s", connectTimeoutMin, connectTimeoutMax),
			Cause:    "the time limit for establishing a connection is outside the accepted range",
			Observed: notStarted,
			Next:     []exit.Action{{Action: fmt.Sprintf("give --connect-timeout a duration from %s to %s, or leave the option out for %s", connectTimeoutMin, connectTimeoutMax, DefaultConnectTimeout)}},
		}
	}
	if s.ConnectParallel != 0 && (s.ConnectParallel < minConnectParallel || s.ConnectParallel > maxConnectParallel) {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageInvalidValue,
			Message:  fmt.Sprintf("--connect-parallel accepts a whole number from %d to %d", minConnectParallel, maxConnectParallel),
			Cause:    "the number of connections that are established at the same time is outside the accepted range",
			Observed: notStarted,
			Next:     []exit.Action{{Action: fmt.Sprintf("give --connect-parallel a whole number from %d to %d, or leave the option out for %d", minConnectParallel, maxConnectParallel, DefaultConnectParallel)}},
		}
	}
	if s.Timeout < 0 {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageInvalidValue,
			Message:  "--timeout accepts a duration above zero",
			Cause:    "the time limit for the work of the invocation is below zero",
			Observed: notStarted,
			Next:     []exit.Action{{Action: "give --timeout a duration above zero, or leave the option out for no limit"}},
		}
	}
	return nil
}

// connectTimeout returns the time limit for the connection to one hop.
func (s Settings) connectTimeout() time.Duration {
	if s.ConnectTimeout == 0 {
		return DefaultConnectTimeout
	}
	return s.ConnectTimeout
}

// connectParallel returns the number of connections that are established
// at the same time.
func (s Settings) connectParallel() int {
	if s.ConnectParallel == 0 {
		return DefaultConnectParallel
	}
	return s.ConnectParallel
}

// connectTimeoutSeconds returns the time limit in whole seconds, the unit
// of OpenSSH. A part of a second counts as a whole one, so the limit is
// never shorter than the one asked for.
func (s Settings) connectTimeoutSeconds() int {
	return int((s.connectTimeout() + time.Second - 1) / time.Second)
}

// authenticationTimeout returns the time limit for the authentication on
// one hop.
func (s Settings) authenticationTimeout() time.Duration {
	if s.Interactive {
		return authenticationTimeoutTerminal
	}
	return authenticationTimeout
}

// hopTimeoutSeconds returns the value of ConnectTimeout for a hop of a
// server behind jump servers. The client of a hop starts together with
// the clients of the hops before it and counts from then on until the hop
// has identified itself, so its limit holds the time of the connection
// and of the authentication of every hop before it. The limit of each hop
// by itself is kept by the dialer, which reads from the logs how far the
// attempt has come.
func (s Settings) hopTimeoutSeconds(h hop) int {
	connect, authentication := s.connectTimeoutSeconds(), int(s.authenticationTimeout()/time.Second)
	return (h.index+1)*connect + h.index*authentication
}

// option is one option of OpenSSH with the value that starshift enforces.
type option struct {
	name  string
	value string
	// commandLine marks the options that every ssh command line repeats
	// with -o.
	commandLine bool
}

// enforcedOptions returns the options that hold for every hop, in the
// order of the generated file. No key, option or variable of starshift
// changes a value of this list; the settings decide only whether the
// client runs in batch mode and how long it waits for a connection.
//
// Connection sharing is off in the generated file. The command line of a
// shared connection and of each of its sessions names the control socket
// in the runtime directory, and a command line takes precedence over the
// file. A process that the client starts for a jump server reads only the
// file and so shares no connection and uses no socket that another
// configuration names.
func enforcedOptions(s Settings) []option {
	options := []option{
		{name: "StrictHostKeyChecking", value: "yes", commandLine: true},
		{name: "UpdateHostKeys", value: "no", commandLine: true},
		{name: "CheckHostIP", value: "no", commandLine: true},
		{name: "VerifyHostKeyDNS", value: "no"},
		{name: "PreferredAuthentications", value: "publickey", commandLine: true},
		{name: "PubkeyAuthentication", value: "yes", commandLine: true},
		{name: "PasswordAuthentication", value: "no"},
		{name: "KbdInteractiveAuthentication", value: "no"},
		{name: "GSSAPIAuthentication", value: "no"},
		{name: "HostbasedAuthentication", value: "no"},
		{name: "GSSAPIDelegateCredentials", value: "no"},
		// A configuration of the operator cannot make the client accept
		// every host key of a loopback address.
		{name: "NoHostAuthenticationForLocalhost", value: "no", commandLine: true},
	}
	if !s.Interactive {
		options = append(options, option{name: "BatchMode", value: "yes", commandLine: true})
	}
	return append(options,
		option{name: "ForwardAgent", value: "no"},
		option{name: "ForwardX11", value: "no"},
		option{name: "Tunnel", value: "no"},
		option{name: "ClearAllForwardings", value: "yes", commandLine: true},
		option{name: "PermitLocalCommand", value: "no", commandLine: true},
		option{name: "RemoteCommand", value: "none"},
		option{name: "RequestTTY", value: "no"},
		option{name: "EscapeChar", value: "none"},
		option{name: "ServerAliveInterval", value: strconv.Itoa(keepAliveInterval)},
		option{name: "ServerAliveCountMax", value: strconv.Itoa(keepAliveCountMax)},
		option{name: optionConnectTimeout, value: strconv.Itoa(s.connectTimeoutSeconds())},
		option{name: "ConnectionAttempts", value: "1"},
		option{name: "ControlMaster", value: "no"},
		option{name: "ControlPath", value: "none"},
		option{name: "ControlPersist", value: "no"},
	)
}

// Configuration is the generated SSH configuration of one invocation: for
// each server the text of the file that every ssh process for that server
// receives with -F.
type Configuration struct {
	settings Settings
	servers  map[string]Server
	// order holds the names of the servers in the order given.
	order []string
	// contents holds the text of the file of each server by its name.
	contents map[string][]byte
}

// NewConfiguration validates the settings and every value of the servers
// and generates the configuration. It reads and writes nothing.
//
// Each server has a file of its own. A file has three parts, and each
// takes precedence over the parts after it, because OpenSSH uses the
// first value it obtains: the enforced options for every host, one
// section with the values of the project configuration for the server,
// and, with the operator profile only, the SSH configuration of the
// operator and of the system.
//
// A section applies to the address of its server, because a section of
// an OpenSSH configuration is selected by the host name alone. With one
// file for each server, two servers that share an address and differ in
// their port, as behind one address that forwards a port to each, receive
// their own values and not those of each other (HST-011).
func NewConfiguration(settings Settings, servers []Server) (*Configuration, error) {
	if err := settings.validate(); err != nil {
		return nil, err
	}
	c := &Configuration{
		settings: settings,
		servers:  make(map[string]Server, len(servers)),
		contents: make(map[string][]byte, len(servers)),
	}
	for _, server := range servers {
		if err := server.validate(settings.Profile); err != nil {
			return nil, err
		}
		if _, twice := c.servers[server.Name]; twice {
			return nil, fmt.Errorf("transport: the server %s is given twice", server.Name)
		}
		c.servers[server.Name] = server
		c.order = append(c.order, server.Name)
		c.contents[server.Name] = render(settings, server, untrusted(settings, server))
	}
	return c, nil
}

// untrusted returns for each hop of a server behind jump servers the
// options that the generated file holds before the trust sources are
// known: with the isolated profile no known hosts file, so that a client
// which were started with that file would accept no host key. A server
// that is reached directly has its trust sources on the command line.
func untrusted(settings Settings, server Server) [][]option {
	trust := make([][]option, len(server.hops()))
	if settings.Profile == ProfileOperator || len(server.Jump) == 0 {
		return trust
	}
	for i := range trust {
		trust[i] = []option{{name: "UserKnownHostsFile", value: noKnownHosts}, {name: "GlobalKnownHostsFile", value: noKnownHosts}}
	}
	return trust
}

// render writes the three parts of the file of one server. Every value
// was validated.
//
// The client starts a process of its own for each jump server and passes
// it this file and none of the options of its command line (F-716). The
// file of a server behind jump servers therefore holds for each hop what
// the command line states otherwise: the trust sources, which are the
// given options of each hop in route order.
func render(settings Settings, server Server, trust [][]option) []byte {
	var b strings.Builder
	b.WriteString("# Generated by starshift for one invocation. Changes have no effect.\n")
	b.WriteString("# Profile: " + settings.Profile.String() + "\n")

	b.WriteString("\nHost *\n")
	for _, o := range enforcedOptions(settings) {
		if o.name == optionConnectTimeout && len(server.Jump) > 0 {
			// The section of each hop states its own value.
			continue
		}
		line(&b, o.name, o.value)
	}

	// The section of the server comes first, then those of its jump
	// servers.
	hops := server.hops()
	writeSection(&b, settings, server.own(), trust[len(hops)-1])
	for i, h := range hops[:len(hops)-1] {
		writeSection(&b, settings, h, trust[i])
	}

	if settings.Profile == ProfileOperator {
		// "Match all" ends the section of the last hop, so that the
		// included files apply whatever the address is.
		b.WriteString("\nMatch all\n")
		if settings.UserConfiguration {
			line(&b, "Include", userConfiguration)
		}
		line(&b, "Include", systemConfiguration)
	}
	return []byte(b.String())
}

// writeSection writes the section of one hop with the values of the
// project configuration.
func writeSection(b *strings.Builder, settings Settings, h hop, trust []option) {
	values, operand := h.settings(), h.operand()
	b.WriteString("\n# " + strings.ToUpper(h.kind()[:1]) + h.kind()[1:] + " ")
	if h.jump() {
		b.WriteString(strconv.Itoa(h.index+1) + " of ")
	}
	b.WriteString(h.server.Name + "\n")
	b.WriteString("Host " + operand + "\n")
	if operand != values.Host {
		line(b, "HostName", values.Host)
	}
	if values.User != "" {
		line(b, "User", values.User)
	}
	if values.Port != 0 {
		line(b, "Port", strconv.Itoa(values.Port))
	}
	if !h.direct() {
		if !h.jump() {
			line(b, "ProxyJump", h.proxyJump())
		}
		if identifier := h.identifier(); identifier != "" {
			line(b, "HostKeyAlias", identifier)
		}
		line(b, optionConnectTimeout, strconv.Itoa(settings.hopTimeoutSeconds(h)))
	}
	switch {
	case h.server.IdentityFile != "":
		// Only this identity is offered, whatever an agent holds.
		line(b, "IdentityFile", quoteArgument(literalPath(h.server.IdentityFile)))
		line(b, "IdentitiesOnly", "yes")
	case settings.Profile == ProfileIsolated:
		// The entry keeps the default key files out of the list of
		// identities; the keys of the agent are still offered.
		line(b, "IdentityFile", "none")
	}
	for _, o := range trust {
		line(b, o.name, o.value)
	}
}

func line(b *strings.Builder, keyword, argument string) {
	b.WriteString(indent + keyword + " " + argument + "\n")
}

// Servers returns the names of the servers of the configuration, in the
// order given.
func (c *Configuration) Servers() []string {
	return append([]string(nil), c.order...)
}

// Content returns the text of the generated file of a server. It is nil
// for a server that the configuration does not hold.
func (c *Configuration) Content(server string) []byte {
	return append([]byte(nil), c.contents[server]...)
}

// Write creates the generated file of every server in the runtime
// directory and returns the path with which their names begin: the file
// of a server is that path, a full stop and the name of the server, as
// FileOf returns it.
func (c *Configuration) Write(directory *RuntimeDir) (string, error) {
	for _, server := range c.order {
		if _, err := directory.WriteFile(configurationName+"."+server, c.contents[server]); err != nil {
			return "", err
		}
	}
	return filepath.Join(directory.Path(), configurationName), nil
}

// named returns the path of the generated file of a server as the client
// receives it with -F. For a server behind jump servers it is relative to
// the runtime directory, in which every client is started: the client
// writes the path without quotes into the command line of the shell that
// starts the process of a jump server, and a path of the runtime
// directory can hold characters with a meaning for a shell. The name of
// the file holds none.
func (c *Configuration) named(file, server string) string {
	if len(c.servers[server].Jump) > 0 {
		return "./" + configurationName + "." + server
	}
	return FileOf(file, server)
}

// FileOf returns the path of the generated file of a server, the value of
// -F for every ssh process for that server. The file is the path that
// Write returned.
func FileOf(file, server string) string {
	return file + "." + server
}

// ResolveArguments returns the complete argument list of an ssh process
// that prints the effective configuration of one server of the
// configuration with "ssh -G" and opens no connection, without the name
// of the program. The file is the path that Write returned.
//
// The list names the generated file of the server with -F, repeats the marked enforced
// options with -o, and places "--" before the destination, so that the
// destination is never read as an option. The argument lists of the
// processes that open a connection are built by the Dialer, which adds
// the trust sources of the invocation to each.
func (c *Configuration) ResolveArguments(file, server string) ([]string, error) {
	if !filepath.IsAbs(file) || strings.ContainsRune(file, 0) {
		return nil, errors.New("transport: the path of the generated configuration file is not absolute")
	}
	target, known := c.servers[server]
	if !known {
		return nil, errors.New("transport: the server has no section in the generated configuration")
	}
	arguments := append([]string{"-G"}, c.enforced(file, server)...)
	return append(arguments, "--", target.destination()), nil
}

// enforced returns the arguments that every ssh process for a server
// carries: the generated file of the server with -F and the marked
// enforced options with -o.
func (c *Configuration) enforced(file, server string) []string {
	return c.enforcedWith(c.named(file, server))
}

// enforcedWith returns the arguments of enforced for a generated file that
// the client receives under the given path.
func (c *Configuration) enforcedWith(path string) []string {
	arguments := []string{"-F", path}
	for _, o := range enforcedOptions(c.settings) {
		if o.commandLine {
			arguments = append(arguments, "-o", o.name+"="+o.value)
		}
	}
	return arguments
}
