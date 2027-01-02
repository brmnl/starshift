package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// What the command releases writes: the types of its document, and the
// result of a run as its document and its text show it.

// releaseKind is the kind of a release record in a document. The kinds
// form a closed enumeration.
type releaseKind string

// releaseKinds returns every kind of a release record.
func releaseKinds() []releaseKind {
	return []releaseKind{state.ReleaseDeploy, state.ReleaseRollback}
}

// recordStatus is the status of a release record in a document. The
// statuses form a closed enumeration.
type recordStatus string

// recordStatuses returns every status of a release record.
func recordStatuses() []recordStatus {
	return []recordStatus{state.StatusPending, state.StatusSucceeded, state.StatusFailed}
}

// replacementMode is the replacement mode of a service in a document. The
// modes form a closed enumeration.
type replacementMode string

// replacementModes returns every replacement mode.
func replacementModes() []replacementMode {
	return []replacementMode{state.ModeStartFirst, state.ModeStopFirst}
}

// uncountedReason is the reason for which a file of the release records
// of a server is not counted. The reasons form a closed enumeration.
type uncountedReason string

// uncountedReasons returns every reason for which a file is not counted.
func uncountedReasons() []uncountedReason {
	return []uncountedReason{
		deploy.UncountedUnparsable, deploy.UncountedMismatch, deploy.UncountedTooLarge,
		deploy.UncountedNoFile, deploy.UncountedFormat, deploy.UncountedName,
	}
}

// gateRecord states what the record of the pre-switch entries of a
// release holds on a server. The values form a closed enumeration.
type gateRecord string

// What the record of the pre-switch entries of a release holds.
const (
	// gateNone: the server holds no record, so no entry of the release
	// started there and none was skipped.
	gateNone gateRecord = "none"
	// gateReadable: the record was read, and the entries are its entries.
	gateReadable gateRecord = "readable"
	// gateUnreadable: the record exists and cannot be read. Every entry
	// then counts as started with an outcome that is not known.
	gateUnreadable gateRecord = "unreadable"
)

// gateRecords returns every value of the record of the pre-switch
// entries.
func gateRecords() []gateRecord {
	return []gateRecord{gateNone, gateReadable, gateUnreadable}
}

// entryState is the recorded state of a pre-switch entry. The states form
// a closed enumeration.
type entryState string

// entryStates returns every recorded state of a pre-switch entry.
func entryStates() []entryState {
	return []entryState{state.EntryStarted, state.EntryCompleted, state.EntryFailed, state.EntrySkipped}
}

// storedDefinition is the stored definition of a service in a document,
// as the release record holds it. It is null without --definition.
type storedDefinition struct {
	value []byte
}

// MarshalJSON writes the definition as the record holds it, and null for
// a definition that is not shown.
func (d storedDefinition) MarshalJSON() ([]byte, error) {
	if len(d.value) == 0 {
		return []byte("null"), nil
	}
	return d.value, nil
}

// releaseEntry is one release of the list in a document.
type releaseEntry struct {
	Release string `json:"release"`
	Version string `json:"version"`
	// Kind, CreatedAt and Operator are those of the newest record of the
	// release on the servers that were read.
	Kind      releaseKind       `json:"kind"`
	CreatedAt *output.Timestamp `json:"created_at"`
	Operator  string            `json:"operator"`
	// The servers on which the release has each status, in the order of
	// the inventory. A release is current on a server whose current
	// release it is. On every other server that records it, the status
	// is that of its newest record there.
	CurrentOn          []string `json:"current_on"`
	PendingOn          []string `json:"pending_on"`
	FailedOn           []string `json:"failed_on"`
	SucceededEarlierOn []string `json:"succeeded_earlier_on"`
	// LimitedToServices states that no record of the release on the
	// servers that were read has the scope all.
	LimitedToServices bool `json:"limited_to_services"`
}

// pendingEntry is a pending record of a server in a document: a run that
// is open or was interrupted.
type pendingEntry struct {
	Release   string            `json:"release"`
	Seq       uint64            `json:"seq"`
	Kind      releaseKind       `json:"kind"`
	Operation string            `json:"operation"`
	Operator  string            `json:"operator"`
	CreatedAt *output.Timestamp `json:"created_at"`
}

// uncountedEntry is a file of the release records of a server that is
// not counted, in a document.
type uncountedEntry struct {
	// File is the absolute path of the file on the server.
	File   string          `json:"file"`
	Reason uncountedReason `json:"reason"`
	Detail string          `json:"detail"`
	// Seq and Release are what the name of the file states, and null for
	// a name that is not that of a record.
	Seq     *uint64 `json:"seq"`
	Release *string `json:"release"`
}

// releasesServerEntry is one selected server in a document.
type releasesServerEntry struct {
	Name    string       `json:"name"`
	Outcome serverResult `json:"outcome"`
	// CurrentRelease is the identifier of the current release of the
	// server, null when no release is current, and "unknown" when the
	// server was not read or when a record that is newer than its newest
	// succeeded record cannot be read. PreviousRelease follows the same
	// rule.
	CurrentRelease  *string `json:"current_release"`
	PreviousRelease *string `json:"previous_release"`
	// Records is the number of release records of the server that were
	// read.
	Records int `json:"records"`
	// Pending holds the pending records, the newest first.
	Pending []pendingEntry `json:"pending"`
	// UnreadableRecords holds the files that are not counted.
	UnreadableRecords []uncountedEntry `json:"unreadable_records"`
}

// recordFailureEntry is the error of a failed record in a document.
type recordFailureEntry struct {
	Phase   string  `json:"phase"`
	Service *string `json:"service"`
	Class   int     `json:"class"`
	Code    *string `json:"code"`
	Message string  `json:"message"`
}

// recordServiceEntry is one application service of a record in a
// document.
type recordServiceEntry struct {
	Name           string          `json:"name"`
	Image          string          `json:"image"`
	Platform       string          `json:"platform"`
	DefinitionHash string          `json:"definition_hash"`
	Mode           replacementMode `json:"mode"`
	// Result is done, failed, not_started or stopped, and null for a
	// service without an outcome.
	Result *string `json:"result"`
	// Definition is the stored definition, and null without --definition.
	Definition storedDefinition `json:"definition"`
}

// recordEntry is one record of the release that the command line names,
// in a document.
type recordEntry struct {
	Seq    uint64       `json:"seq"`
	Kind   releaseKind  `json:"kind"`
	Status recordStatus `json:"status"`
	// Reason is the reason of a failed record: error, not_started,
	// superseded or aborted. It is null for every other record.
	Reason       *string `json:"reason"`
	Version      string  `json:"version"`
	ManifestHash string  `json:"manifest_hash"`
	// ScopeAll states that the record has the scope all. ScopeServices
	// holds the selected services of a record that is limited to
	// services.
	ScopeAll        bool                `json:"scope_all"`
	ScopeServices   []string            `json:"scope_services"`
	PreviousRelease *string             `json:"previous_release"`
	Operation       string              `json:"operation"`
	Operator        string              `json:"operator"`
	ToolVersion     string              `json:"tool_version"`
	CreatedAt       *output.Timestamp   `json:"created_at"`
	FinishedAt      *output.Timestamp   `json:"finished_at"`
	Error           *recordFailureEntry `json:"error"`
	// Services holds the application services in the order of their
	// names.
	Services []recordServiceEntry `json:"services"`
}

// gateEntryEntry is the recorded state of one pre-switch entry in a
// document.
type gateEntryEntry struct {
	Name      string            `json:"name"`
	State     entryState        `json:"state"`
	Where     string            `json:"where"`
	Run       *string           `json:"run"`
	Operation string            `json:"operation"`
	Time      *output.Timestamp `json:"time"`
}

// preSwitchEntry is what a server records of the pre-switch entries of
// the release, in a document.
type preSwitchEntry struct {
	Record  gateRecord       `json:"record"`
	Entries []gateEntryEntry `json:"entries"`
	// AllCompleted states that every entry of the release is recorded as
	// completed, whatever its name: the answer of the operator for a
	// record that could not be read.
	AllCompleted bool `json:"all_completed"`
}

// detailServerEntry is one selected server in the detail of a release.
type detailServerEntry struct {
	Name string `json:"name"`
	// Records holds the records of the release on the server, the newest
	// first. It is empty for a server that does not record the release
	// and for a server that was not read.
	Records []recordEntry `json:"records"`
	// PreSwitch is null for a server that was not read.
	PreSwitch *preSwitchEntry `json:"pre_switch"`
}

// releaseDetail is the release that the command line names, in a
// document.
type releaseDetail struct {
	Release string              `json:"release"`
	Servers []detailServerEntry `json:"servers"`
}

// releasesDocument is the JSON document of the command releases.
type releasesDocument struct {
	output.Document
	// State is the state of the environment.
	State state.EnvironmentState `json:"state"`
	// Recorded is the number of releases that the servers that were read
	// record, and Limit the number of them that the list holds at most.
	// Limit is null with a release on the command line.
	Recorded int  `json:"recorded"`
	Limit    *int `json:"limit"`
	// Releases holds the releases, the newest first. With a release on
	// the command line it holds that release alone, when a server records
	// it.
	Releases []releaseEntry        `json:"releases"`
	Servers  []releasesServerEntry `json:"servers"`
	// Detail is the release that the command line names, and null without
	// one.
	Detail *releaseDetail `json:"detail"`
}

// releasesView is the result of one run of releases, as its text and its
// document show it.
type releasesView struct {
	reading *releasesReading
	servers []*serverRecords
	// summaries holds the releases that are shown, the newest first, and
	// recorded is the number of releases that the servers record.
	summaries []*releaseSummary
	recorded  int
	// read is the number of servers that were read.
	read int
	// ended is the error of a run whose work was ended before every
	// server was settled, or nil.
	ended *exit.StructuredError
	state state.EnvironmentState
}

// document returns the JSON document of the run.
func (v *releasesView) document(errs []*exit.StructuredError, warnings []output.WarningEntry, class exit.Class) releasesDocument {
	l := v.reading
	doc := releasesDocument{
		Document: l.a.newDocument(schemaReleases, l.a.line.command, errs),
		State:    v.state,
		Recorded: v.recorded,
		Releases: make([]releaseEntry, 0, len(v.summaries)),
		Servers:  make([]releasesServerEntry, 0, len(v.servers)),
	}
	doc.Project = output.Optional(l.r.config.Project)
	doc.Environment = output.Optional(l.r.environment)
	for _, d := range l.r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	doc.Warnings = append(doc.Warnings, warnings...)
	// The class of the command follows from the results of all servers,
	// and each error keeps the class that it leads to on its own.
	doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
	if l.options.release == "" {
		limit := l.options.limit
		doc.Limit = &limit
	}
	for _, summary := range v.summaries {
		doc.Releases = append(doc.Releases, releaseEntry{
			Release:            summary.release,
			Version:            summary.newest.Version,
			Kind:               releaseKind(summary.newest.Kind),
			CreatedAt:          output.OptionalTimestamp(summary.newest.Created),
			Operator:           summary.newest.Operator,
			CurrentOn:          listOf(summary.current),
			PendingOn:          listOf(summary.pending),
			FailedOn:           listOf(summary.failed),
			SucceededEarlierOn: listOf(summary.earlier),
			LimitedToServices:  summary.limited,
		})
	}
	for _, server := range v.servers {
		doc.Servers = append(doc.Servers, serverEntryOf(server))
	}
	if l.options.release != "" {
		detail := &releaseDetail{Release: l.options.release, Servers: make([]detailServerEntry, 0, len(v.servers))}
		for _, server := range v.servers {
			entry := detailServerEntry{Name: server.server.Name, Records: []recordEntry{}}
			if server.read {
				for _, record := range server.history.Records {
					if record.Release == l.options.release {
						entry.Records = append(entry.Records, recordEntryOf(record, l.options.definition))
					}
				}
				entry.PreSwitch = preSwitchOf(server.gate)
			}
			detail.Servers = append(detail.Servers, entry)
		}
		doc.Detail = detail
	}
	return doc
}

// listOf returns a list of names as a document writes it: never null.
func listOf(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

// serverEntryOf returns one selected server as a document writes it.
func serverEntryOf(server *serverRecords) releasesServerEntry {
	unknown := output.Unknown
	entry := releasesServerEntry{
		Name: server.server.Name, Outcome: server.result(),
		CurrentRelease: &unknown, PreviousRelease: &unknown,
		Pending: []pendingEntry{}, UnreadableRecords: []uncountedEntry{},
	}
	if !server.read {
		return entry
	}
	if !server.derived.CurrentUnknown {
		entry.CurrentRelease = output.Optional(server.derived.Current)
		entry.PreviousRelease = output.Optional(server.derived.Previous)
	}
	entry.Records = len(server.history.Records)
	for _, record := range server.history.Records {
		if record.Status == state.StatusPending {
			entry.Pending = append(entry.Pending, pendingEntry{
				Release: record.Release, Seq: record.Seq, Kind: releaseKind(record.Kind),
				Operation: record.Operation, Operator: record.Operator, CreatedAt: output.OptionalTimestamp(record.Created),
			})
		}
	}
	for _, file := range server.history.Uncounted {
		uncounted := uncountedEntry{File: state.Dir + "/" + file.File, Reason: uncountedReason(file.Reason), Detail: file.Detail}
		if file.Reason != deploy.UncountedName {
			seq := file.Seq
			uncounted.Seq, uncounted.Release = &seq, output.Optional(file.Release)
		}
		entry.UnreadableRecords = append(entry.UnreadableRecords, uncounted)
	}
	return entry
}

// serviceNames returns the names of the application services of a record
// in ascending order.
func serviceNames(record state.Release) []string {
	names := make([]string, 0, len(record.Services))
	for name := range record.Services {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// recordEntryOf returns one record as a document writes it, with the
// stored definitions of its services when they are asked for.
func recordEntryOf(record state.Release, definitions bool) recordEntry {
	entry := recordEntry{
		Seq: record.Seq, Kind: releaseKind(record.Kind), Status: recordStatus(record.Status), Reason: record.Reason,
		Version: record.Version, ManifestHash: record.ManifestHash,
		ScopeAll: record.Scope.All, ScopeServices: listOf(record.Scope.Services), PreviousRelease: record.Previous,
		Operation: record.Operation, Operator: record.Operator, ToolVersion: record.ToolVersion,
		CreatedAt: output.OptionalTimestamp(record.Created),
		Services:  make([]recordServiceEntry, 0, len(record.Services)),
	}
	if record.Finished != nil {
		entry.FinishedAt = output.OptionalTimestamp(*record.Finished)
	}
	if failure, ok := deploy.FailureOf(record); ok {
		entry.Error = &recordFailureEntry{
			Phase: failure.Phase, Service: output.Optional(failure.Service), Class: failure.Class,
			Code: output.Optional(failure.ErrorCode), Message: failure.Message,
		}
	}
	for _, name := range serviceNames(record) {
		service := record.Services[name]
		shown := recordServiceEntry{
			Name: name, Image: service.Image, Platform: service.Platform, DefinitionHash: service.DefinitionHash,
			Mode: replacementMode(service.Mode), Result: service.Result,
		}
		if definitions {
			shown.Definition = storedDefinition{value: service.Definition}
		}
		entry.Services = append(entry.Services, shown)
	}
	return entry
}

// preSwitchOf returns what a server records of the pre-switch entries of
// the release as a document writes it.
func preSwitchOf(gate gateReading) *preSwitchEntry {
	entry := &preSwitchEntry{Record: gate.record, Entries: make([]gateEntryEntry, 0, len(gate.entries)), AllCompleted: gate.completed}
	for _, recorded := range gate.entries {
		entry.Entries = append(entry.Entries, gateEntryEntry{
			Name: recorded.Name, State: entryState(recorded.State), Where: recorded.Where, Run: recorded.Run,
			Operation: recorded.Operation, Time: output.OptionalTimestamp(recorded.Time),
		})
	}
	return entry
}

// momentOf returns a time of a record for a line of the result, and the
// word unknown for a time that the record does not state.
func momentOf(moment time.Time) string {
	if moment.IsZero() {
		return output.Unknown
	}
	return moment.UTC().Format(time.RFC3339)
}

// write writes the result of the run as text: the state of the
// environment and the list of releases or, for a release that the command
// line names, its records on each server; then one line for each selected
// server in the order of the inventory, the records that cannot be read,
// and the number of servers that were read. What a file of a server
// states is written with its control characters replaced.
func (v *releasesView) write() error {
	l := v.reading
	p := &printer{w: l.a.inv.Stdout}
	selected := len(v.servers)
	if l.options.release == "" {
		p.printf("Environment %s of the project %s: %s\n", l.namespace.Environment(), l.namespace.Project(), v.state)
		v.writeList(p, selected)
	} else {
		v.writeDetail(p, selected)
	}
	p.printf("Servers:\n")
	for _, server := range v.servers {
		p.printf("  %s: %s\n", server.server.Name, v.serverLine(server))
	}
	unreadable := false
	for _, server := range v.servers {
		for _, file := range server.history.Uncounted {
			if !unreadable {
				p.printf("Unreadable records:\n")
				unreadable = true
			}
			p.printf("  %s: %s/%s: %s\n", server.server.Name, state.Dir, lock.Shown(file.File), lock.Shown(file.Detail))
		}
	}
	p.printf("Release records read on %d of %s.\n", v.read, counted(selected, "selected server"))
	return p.err
}

// writeList writes the list of releases: one line per release, the newest
// first, in columns.
func (v *releasesView) writeList(p *printer, selected int) {
	if len(v.summaries) == 0 {
		p.printf("No release is recorded on the servers that were read.\n")
		return
	}
	p.printf("Releases, newest first (%d of %d):\n", len(v.summaries), v.recorded)
	rows := make([][]string, 0, len(v.summaries))
	widths := make([]int, 4)
	for _, summary := range v.summaries {
		row := []string{
			"version " + stated(summary.newest.Version), summary.newest.Kind, momentOf(summary.newest.Created), stated(summary.newest.Operator),
		}
		for i, cell := range row {
			widths[i] = max(widths[i], len(cell))
		}
		rows = append(rows, row)
	}
	for i, summary := range v.summaries {
		row := rows[i]
		p.printf("  %s  %-*s  %-*s  %-*s  %-*s  %s\n", summary.release,
			widths[0], row[0], widths[1], row[1], widths[2], row[2], widths[3], row[3], summary.statuses(selected))
	}
}

// serverLine returns what the line of one selected server states: its
// current release, with each pending record marked as a run that is open
// or was interrupted, or why the server was not read.
func (v *releasesView) serverLine(server *serverRecords) string {
	switch {
	case server.read:
	case server.stopped && v.ended != nil && !server.started:
		return fmt.Sprintf("%s, not started (%s)", output.Unknown, v.ended.Code)
	case server.stopped && v.ended != nil:
		return fmt.Sprintf("%s, not read (%s)", output.Unknown, v.ended.Code)
	case server.err != nil && !server.started:
		return fmt.Sprintf("%s, not started (%s)", output.Unknown, server.err.Code)
	case server.err != nil:
		return fmt.Sprintf("%s, not read (%s)", output.Unknown, server.err.Code)
	default:
		return output.Unknown + ", not read"
	}
	line := "no current release"
	switch {
	case server.derived.CurrentUnknown:
		line = "current release " + output.Unknown + ": a record that is newer than the newest succeeded record cannot be read"
	case server.derived.Current != "":
		line = "current release " + server.derived.Current
	}
	for _, record := range server.history.Records {
		if record.Status == state.StatusPending {
			line += fmt.Sprintf("; record %d of the release %s is pending: a run is open or was interrupted", record.Seq, record.Release)
		}
	}
	return line
}

// writeDetail writes the release that the command line names: its line as
// the list shows it, and for each selected server its records, the newest
// first, with the services of each record, and the recorded state of its
// pre-switch entries.
func (v *releasesView) writeDetail(p *printer, selected int) {
	l := v.reading
	if len(v.summaries) == 0 {
		p.printf("Release %s: recorded on no selected server that was read\n", l.options.release)
		return
	}
	summary := v.summaries[0]
	p.printf("Release %s: version %s, %s\n", summary.release, stated(summary.newest.Version), summary.statuses(selected))
	for _, server := range v.servers {
		if !server.read {
			continue
		}
		var records []state.Release
		for _, record := range server.history.Records {
			if record.Release == l.options.release {
				records = append(records, record)
			}
		}
		if len(records) == 0 {
			p.printf("%s: not recorded\n", server.server.Name)
			continue
		}
		p.printf("%s:\n", server.server.Name)
		for _, record := range records {
			writeRecord(p, record, l.options.definition)
		}
		writeGate(p, server.gate)
	}
}

// writeRecord writes one record of a release: its sequence number, kind,
// status, reason and times, the error of a failed record, and each
// service with its image, its definition hash, its replacement mode and
// its result.
func writeRecord(p *printer, record state.Release, definitions bool) {
	status := record.Status
	if record.Reason != nil {
		status += ", reason " + *record.Reason
	}
	scope := "all"
	if !record.Scope.All {
		scope = "limited to the services " + strings.Join(record.Scope.Services, ", ")
		if len(record.Scope.Services) == 0 {
			scope = "limited to no service"
		}
	}
	finished := "not finished"
	if record.Finished != nil {
		finished = "finished " + momentOf(*record.Finished)
	}
	p.printf("  record %d: %s, %s, scope %s, created %s, %s\n", record.Seq, record.Kind, status, scope, momentOf(record.Created), finished)
	previous := "none"
	if record.Previous != nil {
		previous = *record.Previous
	}
	p.printf("    version %s, manifest hash %s, previous release %s\n", stated(record.Version), stated(record.ManifestHash), previous)
	p.printf("    operation %s, operator %s, recorded by starshift %s\n", record.Operation, stated(record.Operator), stated(record.ToolVersion))
	if failure, ok := deploy.FailureOf(record); ok {
		where := "phase " + stated(failure.Phase)
		if failure.Service != "" {
			where += ", service " + stated(failure.Service)
		}
		code := ""
		if failure.ErrorCode != "" {
			code = " (" + lock.Shown(failure.ErrorCode) + ")"
		}
		p.printf("    error: %s, exit class %d: %s%s\n", where, failure.Class, stated(failure.Message), code)
	}
	for _, name := range serviceNames(record) {
		service := record.Services[name]
		result := "none"
		if service.Result != nil {
			result = *service.Result
		}
		p.printf("    service %s: image %s, platform %s, definition hash %s, mode %s, result %s\n",
			name, stated(service.Image), stated(service.Platform), stated(service.DefinitionHash), service.Mode, result)
		if definitions {
			writeDefinition(p, service.Definition)
		}
	}
}

// writeDefinition writes the stored definition of a service as indented
// JSON, each line with its control characters replaced.
func writeDefinition(p *printer, definition []byte) {
	if len(definition) == 0 {
		p.printf("      definition: none\n")
		return
	}
	p.printf("      definition:\n")
	for line := range strings.Lines(indentJSON(definition)) {
		p.printf("        %s\n", lock.Shown(strings.TrimRight(line, "\n")))
	}
}

// indentJSON returns a JSON value of a record in indented form. A value
// that cannot be indented is returned as it is.
func indentJSON(value []byte) string {
	var indented bytes.Buffer
	if err := json.Indent(&indented, value, "", "  "); err != nil {
		return string(value)
	}
	return indented.String()
}

// writeGate writes the recorded state of the pre-switch entries of the
// release on one server.
func writeGate(p *printer, gate gateReading) {
	switch {
	case gate.record == gateUnreadable:
		p.printf("  pre-switch entries: %s; their record cannot be read, so every entry counts as started with an outcome that is not known\n", output.Unknown)
	case gate.completed:
		p.printf("  pre-switch entries: every entry is recorded as completed, as the operator stated\n")
	case len(gate.entries) == 0:
		p.printf("  pre-switch entries: none recorded\n")
	default:
		p.printf("  pre-switch entries:\n")
		for _, entry := range gate.entries {
			run := ""
			if entry.Run != nil {
				run = ", run " + stated(*entry.Run)
			}
			p.printf("    %s: %s, where %s%s, operation %s, at %s\n", stated(entry.Name), entry.State, stated(entry.Where), run, entry.Operation, momentOf(entry.Time))
		}
	}
}
