package cli

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

const (
	// commandServer is the command whose subcommands act on the servers
	// of the inventory.
	commandServer      = "server"
	commandServerTrust = commandServer + " trust"
	optionFingerprint  = "fingerprint"
	optionAcceptNew    = "accept-new"
	optionReplace      = "replace"
)

// schemaServerTrust identifies the document of the command server trust.
const schemaServerTrust output.Schema = "server-trust/v1"

// warningNotVerified is the code of the warning for host keys that were
// recorded without a comparison of fingerprints.
const warningNotVerified output.WarningCode = "trust.not_verified"

// typedOnly ends the meaning of an option that grants trust: a file of
// the project cannot give the approval that protects the operator from
// the content of that file.
const typedOnly = "; counts only when typed on the command line"

// The statements of every display of offered keys.
const (
	presentedOnly = "These fingerprints are what the network presented. Compare them with values obtained through a trusted channel."
	twoCauses     = "Either the server was replaced or reinstalled, or the connection is intercepted."
)

// nothingRecorded is the observed state of every refusal for one server.
const nothingRecorded = "nothing was recorded for the server, and no server was changed"

// answerYes is the one typed answer on which host keys are recorded.
const answerYes = "yes"

func serverTrustCommand() command {
	return command{
		name:     commandServerTrust,
		group:    groupServers,
		purpose:  "Record the host keys of servers",
		synopsis: "starshift server trust [--servers <selection>] [--fingerprint <fingerprint>]... [--accept-new] [--replace] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Records the host keys of servers in the file .starshift/known_hosts of\n" +
			"the project, after they were confirmed. For each selected server the\n" +
			"command reads the host keys that the server offers, without\n" +
			"authenticating and without sending a credential. A server that the file\n" +
			"already trusts needs no confirmation and is reported as trusted. For\n" +
			"every other server the command shows the name, the address, the port and\n" +
			"the type and SHA-256 fingerprint of each offered key. These fingerprints\n" +
			"are what the network presented: compare them with values obtained\n" +
			"through a trusted channel. On a terminal the keys are recorded only on\n" +
			"the typed answer yes. Without a terminal the command asks nothing and\n" +
			"records keys only with --fingerprint or --accept-new. A host key that\n" +
			"differs from every recorded key is refused unless --replace is given.\n" +
			"The command changes no server: it changes only files in the folder\n" +
			".starshift of the project, which are meant to be committed. This version\n" +
			"does not read the engine identity of a server: the first command that\n" +
			"reaches the engine records it.",
		options: []option{
			{
				name: optionFingerprint, kind: kindList, value: "fingerprint", def: "none",
				meaning: "Record the offered keys that have this SHA-256 fingerprint, obtained from a trusted source, and ask no question; can be repeated; not with --accept-new" + typedOnly,
			},
			{
				name: optionAcceptNew, kind: kindSwitch, def: "off",
				meaning: "Record the keys of a server that no trust source knows, without comparison; not with --fingerprint or --replace" + typedOnly,
			},
			{
				name: optionReplace, kind: kindSwitch, def: "off",
				meaning: "Permit recorded host keys to be replaced by the confirmed keys" + typedOnly,
			},
		},
		globalDefaults: map[string]string{optionServers: "the whole inventory"},
		examples: []string{
			"starshift server trust",
			"starshift server trust --servers web1 --fingerprint SHA256:wUG3LB6bLGIOiS7R4JdBBeEtTAKMUSy4qRgjaXLxXkc",
			"starshift server trust --servers web --ssh-profile isolated --output json",
			"starshift server trust --servers web1 --replace",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The project file trusts every selected server"},
			{class: exit.Failed, when: "The limit of --timeout was reached, or the result could not be written; the error names the recorded host keys"},
			{class: exit.Usage, when: "The command line or the selection of servers is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "A confirmation was declined or could not be asked for, no fingerprint matched, a recorded key differs and --replace is absent, a server could not be reached, or the OpenSSH client is missing or too old"},
		}, signalClasses("the command before every selected server was settled")...),
		documents: []output.Declaration{{
			Schema:      schemaServerTrust,
			Description: "The result of the command server trust: for each selected server whether the project file trusts it, the host keys that it offered and what was recorded. It is written also when a server was not enrolled.",
			Type:        reflect.TypeFor[serverTrustDocument](),
		}},
		run: runServerTrust,
	}
}

// sshProfile is the SSH profile of an invocation in a document. The
// profiles form a closed enumeration.
type sshProfile string

// sshProfiles returns every SSH profile.
func sshProfiles() []sshProfile {
	profiles := make([]sshProfile, 0, len(transport.ProfileNames()))
	for _, name := range transport.ProfileNames() {
		profiles = append(profiles, sshProfile(name))
	}
	return profiles
}

// serverResult is the result of the work of a command on one server. The
// results form a closed enumeration.
type serverResult string

// The results of the work on one server.
const (
	// resultSucceeded: the work on the server completed.
	resultSucceeded serverResult = "succeeded"
	// resultFailed: the work did not complete; the state is known.
	resultFailed serverResult = "failed"
	// resultNotStarted: no work was started on the server.
	resultNotStarted serverResult = "not_started"
	// resultUnknown: the outcome on the server is not known.
	resultUnknown serverResult = output.Unknown
)

// serverResults returns every result of the work on one server.
func serverResults() []serverResult {
	return []serverResult{resultSucceeded, resultFailed, resultNotStarted, resultUnknown}
}

// trustChange is what the command changed in the project file for one
// hop. The changes form a closed enumeration.
type trustChange string

// The changes of the project file for one hop.
const (
	changeNone     trustChange = "none"
	changeRecorded trustChange = "recorded"
	changeReplaced trustChange = "replaced"
)

// trustChanges returns every change of the project file for one hop.
func trustChanges() []trustChange {
	return []trustChange{changeNone, changeRecorded, changeReplaced}
}

// trustConfirmation is the way in which the keys that the command
// recorded were confirmed. The ways form a closed enumeration.
type trustConfirmation string

// The ways in which recorded keys were confirmed.
const (
	// confirmedByNothing: the command recorded no key for the hop.
	confirmedByNothing trustConfirmation = "none"
	// confirmedByAnswer: the typed answer yes on a terminal.
	confirmedByAnswer trustConfirmation = "answer"
	// confirmedByFingerprint: a fingerprint given with --fingerprint.
	confirmedByFingerprint trustConfirmation = "fingerprint"
	// confirmedByTrustSource: with --accept-new, a key that another
	// active trust source holds for the hop.
	confirmedByTrustSource trustConfirmation = "trust_source"
	// notVerified: with --accept-new, no comparison at all.
	notVerified trustConfirmation = "not_verified"
)

// trustConfirmations returns every way in which recorded keys were
// confirmed.
func trustConfirmations() []trustConfirmation {
	return []trustConfirmation{confirmedByNothing, confirmedByAnswer, confirmedByFingerprint, confirmedByTrustSource, notVerified}
}

// keyEntry is a host key in a document: its type and its SHA-256
// fingerprint. The key itself is in the project file.
type keyEntry struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// knownKeyEntry is a host key that a trust source held for a hop before
// the command recorded anything.
type knownKeyEntry struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	// Source names the trust source: the project file, the variable
	// STARSHIFT_KNOWN_HOSTS or a known hosts file by its path.
	Source string `json:"source"`
	// Line is the number of the line in the source, from 1.
	Line int `json:"line"`
}

// trustHopEntry is one hop on the way to a server in a document. A server
// that is reached directly has one hop, the server itself.
type trustHopEntry struct {
	// Host is the address of the hop as the configuration states it.
	Host string `json:"host"`
	// LookupName is the name under which the host keys of the hop are
	// looked up and recorded. It is null when the hop offered no key.
	LookupName *string `json:"lookup_name"`
	// Trusted states whether the project file trusts the hop when the
	// command ends.
	Trusted bool        `json:"trusted"`
	Change  trustChange `json:"change"`
	// ConfirmedBy states how the recorded keys were confirmed.
	ConfirmedBy trustConfirmation `json:"confirmed_by"`
	// Offered holds the keys that the hop offered.
	Offered []keyEntry `json:"offered"`
	// Known holds the keys that the active trust sources held for the hop.
	Known []knownKeyEntry `json:"known"`
	// Recorded holds the keys that the command wrote to the project file.
	Recorded []keyEntry `json:"recorded"`
}

// trustServerEntry is one selected server in a document.
type trustServerEntry struct {
	Name    string       `json:"name"`
	Outcome serverResult `json:"outcome"`
	// Trusted states whether the project file trusts the server when the
	// command ends.
	Trusted bool `json:"trusted"`
	// EngineIdentityDeferred states that the server is enrolled by its
	// host keys alone: the first command that reaches its engine records
	// the engine identity.
	EngineIdentityDeferred bool `json:"engine_identity_deferred"`
	// Hops holds the hops on the way to the server in route order, the
	// server itself last.
	Hops []trustHopEntry `json:"hops"`
}

// serverTrustDocument is the JSON document of the command server trust.
type serverTrustDocument struct {
	output.Document
	SSHProfile sshProfile `json:"ssh_profile"`
	// KnownHostsFile is the path of the project file, relative to the
	// current working directory.
	KnownHostsFile string `json:"known_hosts_file"`
	// Changed states whether the command changed the project file.
	Changed bool               `json:"changed"`
	Servers []trustServerEntry `json:"servers"`
}

// trustOptions holds the options of server trust.
type trustOptions struct {
	fingerprints []transport.Fingerprint
	acceptNew    bool
	replace      bool
}

// readTrustOptions reads the options of server trust and rejects the ones
// that contradict each other and a value that is no fingerprint, before
// the configuration is loaded.
func (a *app) readTrustOptions(cmd *cobra.Command) (trustOptions, error) {
	var o trustOptions
	var err error
	if o.acceptNew, err = cmd.Flags().GetBool(optionAcceptNew); err != nil {
		return o, fmt.Errorf("read the option --%s: %w", optionAcceptNew, err)
	}
	if o.replace, err = cmd.Flags().GetBool(optionReplace); err != nil {
		return o, fmt.Errorf("read the option --%s: %w", optionReplace, err)
	}
	given := a.line.list(optionFingerprint)
	self := a.line.command
	for _, other := range []struct {
		name  string
		given bool
	}{{optionFingerprint, len(given) > 0}, {optionReplace, o.replace}} {
		if o.acceptNew && other.given {
			return o, conflictingOptions(self,
				fmt.Sprintf("--%s and --%s contradict each other", optionAcceptNew, other.name),
				fmt.Sprintf("--%s records keys without comparison and only for a server that no trust source knows, and --%s was given as well", optionAcceptNew, other.name))
		}
	}
	for _, value := range given {
		fingerprint, valid := transport.ParseFingerprint(value)
		if !valid {
			return o, invalidValue(self,
				fmt.Sprintf("%s is not a value of --%s", quote(value), optionFingerprint),
				"a fingerprint is SHA256: followed by 43 characters of base64 without padding; a fingerprint of another hash, such as MD5, is not accepted; the option takes <fingerprint>")
		}
		o.fingerprints = append(o.fingerprints, fingerprint)
	}
	return o, nil
}

func runServerTrust(a *app, cmd *cobra.Command) error {
	options, err := a.readTrustOptions(cmd)
	if err != nil {
		return err
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		t := &trusting{a: a, r: r, options: options, file: r.knownHostsFile()}
		hops := t.fetch(ctx)
		for _, hop := range hops {
			t.decide(ctx, hop)
		}
		// The connections are closed and the runtime directory is removed
		// before the result is reported, also after a signal.
		if err := r.close(ctx); err != nil {
			_ = a.messages.Warning(fmt.Sprintf("the runtime directory of the invocation could not be removed: %v", err))
		}
		return t.end(ctx, hops)
	})
}

// hopTrust is the work of server trust on one server, which is reached
// directly and is therefore its own and only hop.
type hopTrust struct {
	server inventory.Server
	// started states that work was started for the server.
	started bool
	// stopped states that a signal or the limit of --timeout ended the
	// work on the server before the server was settled, or kept it from
	// being started. step then states what was in progress.
	stopped bool
	step    string
	// name is the lookup name under which the client looks the host keys
	// up. It is empty when the server offered no key.
	name string
	// offered holds the keys that the server offered, and known the keys
	// that the active trust sources held for it.
	offered []transport.HostKey
	known   []transport.RecordedKey
	// recorded holds the keys that were written to the project file.
	recorded    []transport.HostKey
	change      trustChange
	confirmedBy trustConfirmation
	// trusted states that the project file trusts the server.
	trusted bool
	// err is the reason why the server is not trusted.
	err *exit.StructuredError
}

// offer returns what the server offered, as the transport returned it.
func (h *hopTrust) offer() transport.HostKeyOffer {
	return transport.HostKeyOffer{Server: h.server.Name, Name: h.name, Keys: h.offered}
}

// where states where the hop is, for a sentence: the server name with the
// address and the port of its lookup name.
func (h *hopTrust) where() string {
	host, port := h.name, "22"
	if inner, ok := strings.CutPrefix(h.name, "["); ok {
		if address, number, found := strings.Cut(inner, "]:"); found {
			host, port = address, number
		}
	}
	return fmt.Sprintf("%s at %s port %s", h.server.Name, host, port)
}

// trusting is one run of server trust.
type trusting struct {
	a       *app
	r       *remote
	options trustOptions
	// file is the path of the project file as output shows it.
	file string
	// warnings holds the warnings of the run for the document.
	warnings []output.WarningEntry
}

// fetch reads the host keys that every selected server offers. The
// servers are started in the order of the inventory, as many at the same
// time as connections are established at the same time. A failure for one
// server does not stop the others. After the context of the work has
// ended, no further server is started: a server that was not started is
// marked as stopped.
func (t *trusting) fetch(ctx context.Context) []*hopTrust {
	names := make([]string, 0, len(t.r.servers))
	for _, server := range t.r.servers {
		names = append(names, server.Name)
	}
	_ = t.a.messages.Notice(fmt.Sprintf("Reading the host keys of %s of the environment %s: %s.",
		counted(len(names), "server"), t.r.environment, strings.Join(names, ", ")))

	hops := make([]*hopTrust, len(t.r.servers))
	places := make(chan struct{}, t.r.dialer.Parallel())
	var group sync.WaitGroup
	for i, server := range t.r.servers {
		hop := &hopTrust{server: server, change: changeNone, confirmedBy: confirmedByNothing}
		hops[i] = hop
		if refusal, unsupported := t.r.unsupported[server.Name]; unsupported {
			hop.err = refusal
			continue
		}
		taken := false
		select {
		case places <- struct{}{}:
			taken = true
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			if taken {
				<-places
			}
			hop.stopped = true
			continue
		}
		hop.started = true
		group.Go(func() {
			defer func() { <-places }()
			offer, err := t.r.dialer.FetchHostKeys(ctx, server.Name)
			if err != nil {
				t.fail(ctx, hop, err, "the host keys of the server %s were being read")
				return
			}
			hop.name, hop.offered = offer.Name, offer.Keys
		})
	}
	group.Wait()
	return hops
}

// fail settles a server whose work did not complete. When a signal or the
// limit of --timeout ended the context of the work, and err is not the
// structured error of another condition, the server is marked as stopped
// in the step, a sentence with a place for the server name: the one error
// of that end is reported for the command and not for each server. Every
// other error becomes the structured error of the server.
func (t *trusting) fail(ctx context.Context, hop *hopTrust, err error, step string) {
	var known *exit.StructuredError
	other := errors.As(err, &known) && known.Code != exit.TimeoutInvocation
	if _, ended := stop.Reason(ctx); ended && !other {
		hop.stopped, hop.step = true, fmt.Sprintf(step, hop.server.Name)
		return
	}
	e := *structured(err)
	if e.Scope.Server == "" {
		e.Scope.Server = hop.server.Name
	}
	if known == nil {
		// An internal error: it occurred while servers were contacted.
		e.Observed = nothingRecorded
	}
	hop.err = &e
}

// decide settles one server whose keys were read: it is trusted already,
// its keys are recorded after their confirmation, or it is refused with
// the reason. After the context of the work has ended, a server that the
// project file trusts is still reported as trusted, which needs no
// question and no change. Every other server is marked as stopped:
// nothing is asked and nothing is recorded any more.
func (t *trusting) decide(ctx context.Context, hop *hopTrust) {
	if hop.err != nil || hop.stopped {
		return
	}
	// The transport reads every active trust source of the profile. Its
	// error states that the keys of the server must not be recorded.
	known, refusal := t.r.dialer.RecordedKeys(ctx, hop.offer())
	hop.known = known
	var inProject, elsewhere []transport.RecordedKey
	for _, key := range hop.known {
		if key.InProjectFile() {
			inProject = append(inProject, key)
		} else {
			elsewhere = append(elsewhere, key)
		}
	}
	switch {
	case refusal == nil && len(held(hop.offered, inProject)) > 0:
		// The project file trusts the hop. Its keys are neither replaced
		// nor added to, whatever the options.
		hop.trusted = true
	case ctx.Err() != nil:
		t.fail(ctx, hop, ctx.Err(), "the host keys of the server %s waited for their confirmation")
	case refusal != nil:
		t.fail(ctx, hop, refusal, "the trust sources of the server %s were being read")
	case len(inProject) > 0, len(elsewhere) > 0 && len(held(hop.offered, elsewhere)) == 0:
		t.changed(ctx, hop)
	default:
		t.enrol(ctx, hop, elsewhere)
	}
}

// held returns the offered keys that are among the recorded keys.
func held(offered []transport.HostKey, recorded []transport.RecordedKey) []transport.HostKey {
	var keys []transport.HostKey
	for _, key := range offered {
		if slices.ContainsFunc(recorded, func(r transport.RecordedKey) bool { return r.Holds(key) }) {
			keys = append(keys, key)
		}
	}
	return keys
}

// changed settles a server whose recorded keys all differ from the keys
// that it offers. Without --replace nothing is recorded, whatever the
// other options. With it the recorded and the offered fingerprints are
// shown, and the confirmed keys take the place of the recorded ones in
// the project file; no other trust source is changed.
func (t *trusting) changed(ctx context.Context, hop *hopTrust) {
	if !t.options.replace {
		hop.err = keyChanged(hop)
		return
	}
	if keys, by, confirmed := t.confirm(ctx, hop, true); confirmed {
		t.record(ctx, hop, keys, by, true)
	}
}

// enrol settles a server that the project file does not know and whose
// offered keys no other trust source contradicts. elsewhere holds the
// keys that the other active trust sources hold for it.
func (t *trusting) enrol(ctx context.Context, hop *hopTrust, elsewhere []transport.RecordedKey) {
	if !t.options.acceptNew {
		if keys, by, confirmed := t.confirm(ctx, hop, false); confirmed {
			t.record(ctx, hop, keys, by, false)
		}
		return
	}
	if len(elsewhere) > 0 {
		// The hop is not new: exactly the offered keys that another
		// trust source holds are recorded, and the source is named.
		keys := held(hop.offered, elsewhere)
		if t.record(ctx, hop, keys, confirmedByTrustSource, false) {
			_ = t.a.messages.Notice(fmt.Sprintf("Server %s: recorded %s, which another trust source holds: %s.",
				hop.server.Name, listKeys(keys), listSources(elsewhere, keys)))
		}
		return
	}
	if !t.record(ctx, hop, hop.offered, notVerified, false) {
		return
	}
	// The warning is written at every verbosity.
	text := fmt.Sprintf("the host keys of the server %s were recorded without verification: %s; compare these fingerprints with values obtained through a trusted channel",
		hop.server.Name, listKeys(hop.recorded))
	_ = t.a.messages.Warning(text)
	t.warnings = append(t.warnings, output.WarningEntry{
		Code:    warningNotVerified,
		Message: text,
		Scope:   output.ScopeOf(exit.Scope{Server: hop.server.Name}),
	})
}

// confirm obtains the confirmation of the keys that a server offers and
// returns the confirmed keys with the way of their confirmation. With
// --fingerprint these are exactly the offered keys whose fingerprint
// equals a given value, and no question is asked. Otherwise the keys are
// shown and confirmed by the typed answer yes, on a terminal only. It
// reports false, with the reason as the error of the hop, when nothing is
// confirmed.
func (t *trusting) confirm(ctx context.Context, hop *hopTrust, replace bool) ([]transport.HostKey, trustConfirmation, bool) {
	if len(t.options.fingerprints) > 0 {
		var keys []transport.HostKey
		for _, key := range hop.offered {
			if slices.ContainsFunc(t.options.fingerprints, key.Matches) {
				keys = append(keys, key)
			}
		}
		if replace {
			_ = t.a.messages.Notice(strings.TrimSuffix(hop.display(true), "\n"))
		}
		if len(keys) == 0 {
			hop.err = noMatch(hop)
			return nil, confirmedByNothing, false
		}
		return keys, confirmedByFingerprint, true
	}
	if !t.a.settings.Interactive {
		hop.err = cannotAsk(hop, replace)
		return nil, confirmedByNothing, false
	}
	question := fmt.Sprintf("Record these keys for %s in %s?", hop.server.Name, t.file)
	if replace {
		question = fmt.Sprintf("Replace the recorded keys of %s in %s with the offered keys?", hop.server.Name, t.file)
	}
	// The question is shown at every verbosity. An invocation without a
	// standard input gives no answer.
	stdin := t.a.inv.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	// A signal ends a question that waits for its answer: nothing is
	// recorded for the server then.
	answer, err := output.AskContext(ctx, output.Confirmation{
		Impact:   strings.Split(strings.TrimSuffix(hop.display(replace), "\n"), "\n"),
		Question: question,
		Typed:    answerYes,
		Option:   "--" + optionFingerprint,
	}, true, stdin, t.a.inv.Stderr)
	switch ended := ctx.Err(); {
	case ended != nil:
		t.fail(ctx, hop, ended, "the host keys of the server %s waited for their confirmation")
	case answer == output.AnswerYes:
		return hop.offered, confirmedByAnswer, true
	case answer == output.AnswerAbsent && err != nil:
		// The question could not be written, so it was not asked.
		t.fail(ctx, hop, err, "the question about the host keys of the server %s was being asked")
	default:
		hop.err = declined(hop, replace)
	}
	return nil, confirmedByNothing, false
}

// display returns what is shown before the keys of a server are
// confirmed: the server name, the address and the port, the type and the
// fingerprint of each offered key, the keys that trust sources hold with
// their places, and the statement that the fingerprints are to be
// compared with values obtained through a trusted channel.
func (h *hopTrust) display(replace bool) string {
	var b strings.Builder
	keys := func(title string) {
		b.WriteString(title + "\n")
		for _, key := range h.offered {
			fmt.Fprintf(&b, "  %s  %s\n", key.Type(), key.Fingerprint())
		}
	}
	known := func(title string) {
		if len(h.known) == 0 {
			return
		}
		b.WriteString(title + "\n")
		for _, key := range h.known {
			fmt.Fprintf(&b, "  %s  %s  %s, line %d\n", key.Type, key.Fingerprint, key.Source, key.Line)
		}
	}
	if replace {
		fmt.Fprintf(&b, "The host keys that the server %s offers differ from every key recorded for it.\n", h.where())
		known("Recorded keys:")
		keys("Offered keys:")
		b.WriteString(twoCauses + "\n")
	} else {
		keys(fmt.Sprintf("Server %s offers these host keys:", h.where()))
		known("Keys that trust sources hold for it:")
	}
	b.WriteString(presentedOnly + "\n")
	return b.String()
}

// record writes the confirmed keys of a server to the project file,
// under the lock of that file, and reports whether the project file
// trusts the server afterwards. With replace, the other records of the
// server are removed.
func (t *trusting) record(ctx context.Context, hop *hopTrust, keys []transport.HostKey, by trustConfirmation, replace bool) bool {
	write, change := t.r.project.Add, changeRecorded
	if replace {
		write, change = t.r.project.Replace, changeReplaced
	}
	changed, err := write(ctx, hop.name, keys, hop.server.Name)
	var others *transport.RecordedKeysError
	switch {
	case errors.As(err, &others):
		// Another invocation recorded other keys for the server since the
		// project file was read. The keys are read again for the error.
		known, refusal := t.r.dialer.RecordedKeys(ctx, hop.offer())
		if hop.known = known; refusal != nil {
			t.fail(ctx, hop, refusal, "the trust sources of the server %s were being read")
			return false
		}
		hop.err = keyChanged(hop)
		return false
	case err != nil:
		t.fail(ctx, hop, err, "the host keys of the server %s were being recorded")
		return false
	}
	hop.trusted = true
	if changed {
		hop.recorded, hop.change, hop.confirmedBy = keys, change, by
	}
	return changed
}

// listKeys names keys in a sentence, each with its type and fingerprint.
func listKeys(keys []transport.HostKey) string {
	listed := make([]string, 0, len(keys))
	for _, key := range keys {
		listed = append(listed, key.Type()+" "+key.Fingerprint())
	}
	return strings.Join(listed, "; ")
}

// listRecorded names recorded keys in a sentence, each with its place.
func listRecorded(keys []transport.RecordedKey) string {
	listed := make([]string, 0, len(keys))
	for _, key := range keys {
		listed = append(listed, fmt.Sprintf("the %s key with the fingerprint %s in %s, line %d", key.Type, key.Fingerprint, key.Source, key.Line))
	}
	return strings.Join(listed, "; ")
}

// listSources names the places of the recorded keys that are among the
// given keys.
func listSources(recorded []transport.RecordedKey, keys []transport.HostKey) string {
	var listed []string
	for _, r := range recorded {
		if slices.ContainsFunc(keys, r.Holds) {
			listed = append(listed, fmt.Sprintf("%s, line %d", r.Source, r.Line))
		}
	}
	return strings.Join(listed, "; ")
}

// keyChanged returns the error of a server whose recorded keys all differ
// from the keys that it offers, while --replace was not given.
func keyChanged(hop *hopTrust) *exit.StructuredError {
	recorded := hop.known
	next := []exit.Action{{
		Action:  "obtain the fingerprint of the new key through a trusted channel and compare it with the offered one, which is only what the network presented; then record the key in place of the recorded ones with --replace",
		Command: "starshift server trust --servers " + hop.server.Name + " --replace",
	}}
	if slices.ContainsFunc(recorded, func(key transport.RecordedKey) bool { return !key.InProjectFile() }) {
		next = append(next, exit.Action{Action: "remove the stale key from every other trust source by hand: starshift changes the project file only"})
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.SSHHostKeyChanged,
		Message: fmt.Sprintf("the host key of the server %s has changed", hop.server.Name),
		Scope:   exit.Scope{Server: hop.server.Name},
		Cause: fmt.Sprintf("the server %s offers %s, which differs from every key recorded for it: %s; either the server was replaced or reinstalled, or the connection is intercepted",
			hop.where(), listKeys(hop.offered), listRecorded(recorded)),
		Observed: nothingRecorded,
		Next:     next,
	}
}

// noMatch returns the error of a server none of whose offered keys has a
// fingerprint that was given with --fingerprint.
func noMatch(hop *hopTrust) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TrustFingerprintMismatch,
		Message:  fmt.Sprintf("no given fingerprint matches a host key that the server %s offers", hop.server.Name),
		Scope:    exit.Scope{Server: hop.server.Name},
		Cause:    fmt.Sprintf("the server %s offers %s, and --%s names none of these fingerprints", hop.where(), listKeys(hop.offered), optionFingerprint),
		Observed: nothingRecorded,
		Next: []exit.Action{{
			Action: "obtain the fingerprint of a host key of the server through a trusted channel and compare it with the offered ones, which are only what the network presented; " +
				"a fingerprint that differs from every offered one can mean that the connection is intercepted",
		}},
	}
}

// cannotAsk returns the error of a server whose keys need a confirmation
// while no question can be asked. It names the option that answers the
// question in advance after a comparison of fingerprints.
func cannotAsk(hop *hopTrust, replace bool) *exit.StructuredError {
	command := "starshift server trust --servers " + hop.server.Name
	if replace {
		command += " --" + optionReplace
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.ConfirmationRequired,
		Message: fmt.Sprintf("the host keys of the server %s need a confirmation, and no question can be asked without a terminal", hop.server.Name),
		Scope:   exit.Scope{Server: hop.server.Name},
		Cause: fmt.Sprintf("standard input and standard error are not both terminals, and --%s was not given; the server %s offers %s",
			optionFingerprint, hop.where(), listKeys(hop.offered)),
		Observed: nothingRecorded,
		Next: []exit.Action{
			{Action: fmt.Sprintf("obtain the fingerprint of the host key through a trusted channel, compare it with the offered one, which is only what the network presented, and give it with --%s <fingerprint>", optionFingerprint)},
			{Action: "or run the command on a terminal and answer after the comparison", Command: command},
		},
	}
}

// declined returns the error of a server whose keys were shown and not
// confirmed with the typed answer.
func declined(hop *hopTrust, replace bool) *exit.StructuredError {
	command := "starshift server trust --servers " + hop.server.Name
	if replace {
		command += " --" + optionReplace
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ConfirmationDeclined,
		Message:  fmt.Sprintf("the host keys of the server %s were not confirmed", hop.server.Name),
		Scope:    exit.Scope{Server: hop.server.Name},
		Cause:    fmt.Sprintf("the answer to the question was not %s; an empty answer and the end of input decline as well", answerYes),
		Observed: nothingRecorded,
		Next: []exit.Action{{
			Action:  fmt.Sprintf("compare the fingerprints with values obtained through a trusted channel, then run the command again and type %s", answerYes),
			Command: command,
		}},
	}
}

// end reports the result of the run: on standard output the result of
// every server or, with JSON output, the document of the command, and on
// standard error each error. When a signal ended work on a server, or
// kept a server from being started, the exit class is that of the signal.
// Otherwise it is 4 when a server was refused, otherwise the class of the
// first error, otherwise 0. A signal that arrived when every server was
// settled changes nothing.
func (t *trusting) end(ctx context.Context, hops []*hopTrust) error {
	a := t.a
	var errs []*exit.StructuredError
	ended := t.stopError(ctx, hops)
	if ended != nil {
		errs = append(errs, ended)
	}
	trusted, changed := 0, false
	for _, hop := range hops {
		if hop.err != nil {
			errs = append(errs, hop.err)
		}
		if hop.trusted {
			trusted++
		}
		changed = changed || hop.change != changeNone
	}
	var primary *exit.StructuredError
	switch {
	case ended != nil && ended.Code == exit.InterruptedSignal:
		primary = ended
	case len(errs) > 0:
		primary = errs[0]
		if i := slices.IndexFunc(errs, func(e *exit.StructuredError) bool { return e.Class == exit.Refused }); i >= 0 {
			primary = errs[i]
		}
	}

	// The keys that were recorded stay, whether or not the result can be
	// written.
	var recorded []string
	for _, hop := range hops {
		if hop.change != changeNone && !slices.Contains(recorded, hop.server.Name) {
			recorded = append(recorded, hop.server.Name)
		}
	}
	done := "no server was changed, and no host key was recorded"
	if len(recorded) > 0 {
		done = "no server was changed; the host keys of " + strings.Join(recorded, ", ") + " were recorded in the project file"
	}
	a.stands(standing{observed: done})
	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, t.document(hops, errs, primary, changed))
	} else {
		written = t.writeResult(hops, trusted, ended)
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if primary != nil {
		// The exit class of the error stands, whether or not the result
		// could be written.
		return &reportedError{err: primary}
	}
	if written != nil {
		return fmt.Errorf("write the result of the command: %w", written)
	}
	return nil
}

// stopError returns the one error of a run whose work a signal or the
// limit of --timeout ended before every server was settled, or nil when
// no server was stopped. It names the step in progress, the servers whose
// work was ended and the servers that were not started.
func (t *trusting) stopError(ctx context.Context, hops []*hopTrust) *exit.StructuredError {
	reason, ended := stop.Reason(ctx)
	if !ended {
		return nil
	}
	var cut, waiting []string
	step := ""
	for _, hop := range hops {
		switch {
		case !hop.stopped:
		case hop.started:
			cut = append(cut, hop.server.Name)
			if step == "" {
				step = hop.step
			}
		default:
			waiting = append(waiting, hop.server.Name)
		}
	}
	var observed []string
	if len(cut) > 0 {
		observed = append(observed, fmt.Sprintf("the work on %s was ended", servers(cut)))
	} else {
		step = "the selected servers waited for their turn"
	}
	if len(waiting) > 0 {
		observed = append(observed, fmt.Sprintf("no work was started on %s", servers(waiting)))
	}
	if len(observed) == 0 {
		return nil
	}
	server, recorded := "", "nothing was recorded for these servers, and no server was changed"
	if stopped := slices.Concat(cut, waiting); len(stopped) == 1 {
		server, recorded = stopped[0], nothingRecorded
	}
	return stopError(reason, server, step, strings.Join(observed, ", and ")+"; "+recorded)
}

// servers names servers in a sentence: "the server web1", or "the servers
// web1, web2 and db1".
func servers(names []string) string {
	if len(names) == 1 {
		return "the server " + names[0]
	}
	return "the servers " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// document returns the JSON document of the run.
func (t *trusting) document(hops []*hopTrust, errs []*exit.StructuredError, primary *exit.StructuredError, changed bool) serverTrustDocument {
	doc := serverTrustDocument{
		Document:       t.a.newDocument(schemaServerTrust, t.a.line.command, errs),
		SSHProfile:     sshProfile(t.r.profile.String()),
		KnownHostsFile: t.file,
		Changed:        changed,
		Servers:        make([]trustServerEntry, 0, len(hops)),
	}
	doc.Project = output.Optional(t.r.config.Project)
	doc.Environment = output.Optional(t.r.environment)
	for _, d := range t.r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	doc.Warnings = append(doc.Warnings, t.warnings...)
	switch {
	case primary == nil && !changed:
		doc.Outcome = output.OutcomeUnchanged
	case primary == nil:
	case primary.Class == exit.Refused && !slices.ContainsFunc(errs, func(e *exit.StructuredError) bool { return e.Code != exit.ConfirmationDeclined }):
		doc.ExitClass, doc.Outcome = primary.Class, output.OutcomeDeclined
	default:
		doc.ExitClass, doc.Outcome = primary.Class, output.OutcomeOf(primary.Class)
	}
	for _, hop := range hops {
		entry := trustHopEntry{
			Host:        hop.server.Host,
			LookupName:  output.Optional(hop.name),
			Trusted:     hop.trusted,
			Change:      hop.change,
			ConfirmedBy: hop.confirmedBy,
			Offered:     keyEntries(hop.offered),
			Known:       make([]knownKeyEntry, 0, len(hop.known)),
			Recorded:    keyEntries(hop.recorded),
		}
		for _, key := range hop.known {
			entry.Known = append(entry.Known, knownKeyEntry{Type: key.Type, Fingerprint: key.Fingerprint, Source: key.Source, Line: key.Line})
		}
		doc.Servers = append(doc.Servers, trustServerEntry{
			Name:                   hop.server.Name,
			Outcome:                hop.result(),
			Trusted:                hop.trusted,
			EngineIdentityDeferred: hop.trusted,
			Hops:                   []trustHopEntry{entry},
		})
	}
	return doc
}

// result returns the result of the work on the server.
func (h *hopTrust) result() serverResult {
	switch {
	case !h.started:
		return resultNotStarted
	case h.err != nil || h.stopped:
		return resultFailed
	default:
		return resultSucceeded
	}
}

// keyEntries returns keys as a document writes them.
func keyEntries(keys []transport.HostKey) []keyEntry {
	entries := make([]keyEntry, 0, len(keys))
	for _, key := range keys {
		entries = append(entries, keyEntry{Type: key.Type(), Fingerprint: key.Fingerprint()})
	}
	return entries
}

// words states how recorded keys were confirmed, for the result.
func (c trustConfirmation) words() string {
	switch c {
	case confirmedByAnswer:
		return "confirmed by the typed answer"
	case confirmedByFingerprint:
		return "confirmed by a given fingerprint"
	case confirmedByTrustSource:
		return "held by another trust source"
	default:
		return "not verified"
	}
}

// writeResult writes the result of the run as text: one block for each
// selected server in the order of the inventory, and the number of
// servers that the project file trusts. ended is the error of a run whose
// work was ended before every server was settled, or nil.
func (t *trusting) writeResult(hops []*hopTrust, trusted int, ended *exit.StructuredError) error {
	p := &printer{w: t.a.inv.Stdout}
	for _, hop := range hops {
		switch {
		case hop.stopped && ended != nil && !hop.started:
			p.printf("%s: not started (%s)\n", hop.server.Name, ended.Code)
			continue
		case hop.stopped && ended != nil:
			p.printf("%s: not trusted (%s)\n", hop.server.Name, ended.Code)
			for _, key := range hop.offered {
				p.printf("  offered   %s  %s\n", key.Type(), key.Fingerprint())
			}
			continue
		case hop.err != nil:
			p.printf("%s: not trusted (%s)\n", hop.server.Name, hop.err.Code)
			for _, key := range hop.offered {
				p.printf("  offered   %s  %s\n", key.Type(), key.Fingerprint())
			}
			continue
		case hop.change == changeNone:
			p.printf("%s: trusted\n", hop.server.Name)
			for _, key := range hop.known {
				if key.InProjectFile() && slices.ContainsFunc(hop.offered, key.Holds) {
					p.printf("  trusted   %s  %s  %s, line %d\n", key.Type, key.Fingerprint, key.Source, key.Line)
				}
			}
		default:
			p.printf("%s: %s, %s\n", hop.server.Name, hop.change, hop.confirmedBy.words())
			for _, key := range hop.recorded {
				p.printf("  recorded  %s  %s\n", key.Type(), key.Fingerprint())
			}
		}
		p.printf("  engine identity: not recorded; the first command that reaches the engine records it\n")
	}
	p.printf("%s trusts %d of %s.\n", t.file, trusted, counted(len(hops), "selected server"))
	return p.err
}
