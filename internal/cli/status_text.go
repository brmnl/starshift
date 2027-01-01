package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/output"
)

// The text form of the status (docs/spec/14-operations.md, OPR-007). An
// unknown value is printed as the word unknown, a value that does not
// apply as "-". The wording and the layout are no stable interface.

// notApplicable is the cell of a value that does not apply.
const notApplicable = "-"

// table writes rows under a header, each column as wide as its widest
// cell, with two spaces between the columns and none after the last.
func table(p *printer, header []string, rows [][]string) {
	widths := make([]int, len(header))
	for _, row := range append([][]string{header}, rows...) {
		for i, cell := range row {
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	for _, row := range append([][]string{header}, rows...) {
		var line strings.Builder
		for i, cell := range row {
			line.WriteString(cell)
			if i < len(row)-1 {
				line.WriteString(strings.Repeat(" ", widths[i]-len([]rune(cell))+2))
			}
		}
		p.printf("%s\n", line.String())
	}
}

// cell returns a value that is a string or null as a cell.
func cell(value *string) string {
	if value == nil || *value == "" {
		return notApplicable
	}
	return *value
}

// shortDigest returns a digest with 12 hexadecimal digits after the name
// of its algorithm.
func shortDigest(digest string) string {
	algorithm, hexadecimal, found := strings.Cut(digest, ":")
	if !found || len(hexadecimal) <= 12 {
		return digest
	}
	return algorithm + ":" + hexadecimal[:12]
}

// serviceRow returns the row of a service in the table of services.
func (v *statusView) serviceRow(server string, service statusService) []string {
	name := service.Name
	if configured, declared := v.declared(service.Name); !declared {
		name += " (not declared)"
	} else if !configured.Enabled {
		name += " (disabled)"
	}
	shown := string(service.State)
	if service.Change != nil && *service.Change == "pending change" {
		shown += ", pending change"
	}
	release := cell(service.Release)
	if service.Kind == kindStateful {
		release = cell(service.Image)
		if release != notApplicable && release != output.Unknown {
			release = shortDigest(release)
		}
	}
	health := string(service.Health)
	if service.Health == healthNone {
		health = notApplicable
	}
	route := string(service.Route.State)
	if service.Route.State == routeNone {
		route = notApplicable
	}
	drift := string(service.Drift.State)
	if service.Drift.State == statePresent {
		drift = strconv.Itoa(len(service.Drift.Entries))
	}
	return []string{server, name, string(service.Kind), shown, release, health, route, service.Leftovers.String(), drift}
}

// writeStatus writes the text form of the status: the heading, the table
// of services, the table of servers, the summary of releases, and one
// line for each problem, each drift entry and each kept log tail.
func writeStatus(p *printer, v *statusView, at time.Time, releases statusReleases, servers []statusServer, problems []statusProblem) error {
	p.printf("Project %s, environment %s, observed at %s\n\n", v.project, v.environment, at.UTC().Format(time.RFC3339))
	var services, hosts [][]string
	for _, server := range servers {
		for _, service := range server.Services {
			services = append(services, v.serviceRow(server.Name, service))
		}
		interrupted := string(server.InterruptedRun.State)
		if server.InterruptedRun.State == statePresent {
			interrupted = cell(server.InterruptedRun.Release)
		}
		reachable := "yes"
		if server.Reachability == serverUnreachable {
			reachable = "no"
		}
		hosts = append(hosts, []string{server.Name, reachable, string(server.Lock.State), interrupted, string(server.Hooks.State), string(server.Ingress.State)})
	}
	if len(services) > 0 {
		table(p, []string{"SERVER", "SERVICE", "KIND", "STATE", "RELEASE", "HEALTH", "ROUTE", "LEFTOVER", "DRIFT"}, services)
		p.printf("\n")
	}
	table(p, []string{"SERVER", "REACHABLE", "LOCK", "INTERRUPTED", "HOOKS", "INGRESS"}, hosts)
	p.printf("\nReleases: %s\n", releases.State)
	for _, group := range releases.Groups {
		p.printf("  %s: %s\n", group.Release, strings.Join(group.Servers, ", "))
	}
	for _, server := range servers {
		if server.UnreachableReason != nil {
			p.printf("Server %s is unreachable: %s\n", server.Name, *server.UnreachableReason)
		}
		if server.Lock.State == lockIsHeld {
			p.printf("Lock of %s: held by the operation %s (%s, %s) since %s\n", server.Name, cell(server.Lock.Operation), cell(server.Lock.Command), cell(server.Lock.Holder), cell(server.Lock.Since))
		}
		if server.Freeze.State == stateFrozen {
			p.printf("Freeze on %s since %s: %s\n", server.Name, cell(server.Freeze.Since), cell(server.Freeze.Reason))
		}
	}
	for _, problem := range problems {
		subject := problem.Server
		if problem.Service != nil {
			subject += ": " + *problem.Service
		}
		p.printf("Problem: %s: %s: %s. Next: %s\n", subject, problem.Kind, problem.Observed, problem.Next)
	}
	for _, server := range servers {
		for _, entry := range server.Drift.Entries {
			p.printf("Drift: %s: %s: %s: expected %s, observed %s. Next: %s\n", server.Name, entry.Kind, entry.Object, entry.Expected, entry.Observed, entry.Next)
		}
		for _, service := range server.Services {
			for _, entry := range service.Drift.Entries {
				p.printf("Drift: %s: %s: %s: %s: expected %s, observed %s. Next: %s\n", server.Name, service.Name, entry.Kind, entry.Object, entry.Expected, entry.Observed, entry.Next)
			}
		}
	}
	for _, server := range servers {
		for _, tail := range server.KeptLogTails {
			p.printf("Kept log tail: %s: %s: %s: %s\n", server.Name, tail.Service, tail.Time, tail.File)
		}
	}
	return p.err
}

// writeContainers writes the text form of the list of containers
// (OPR-014), and with --all the section of the containers that are not
// managed.
func (st *statusRun) writeContainers(sights []*serverSight) error {
	p := &printer{w: st.a.inv.Stdout}
	var rows, others [][]string
	for _, s := range sights {
		containers, unmanaged := st.listed(s)
		for _, c := range containers {
			shown := c.State
			if c.ExitCode != nil {
				shown += " (" + c.ExitCode.String() + ")"
			}
			health := string(c.Health)
			if c.Health == healthNone {
				health = notApplicable
			}
			created := notApplicable
			if c.CreatedAt != nil {
				created = string(*c.CreatedAt)
			}
			rows = append(rows, []string{c.Server, c.Name, cell(c.Service), cell(c.Release), string(c.Role), shown, health, created, shortDigest(c.Image)})
		}
		for _, c := range unmanaged {
			created := notApplicable
			if c.CreatedAt != nil {
				created = string(*c.CreatedAt)
			}
			others = append(others, []string{c.Server, c.Name, c.State, created, shortDigest(c.Image)})
		}
		if !s.reachable || s.surveyErr != nil {
			p.printf("Server %s: the containers were not read\n", s.server.Name)
		}
	}
	table(p, []string{"SERVER", "CONTAINER", "SERVICE", "RELEASE", "ROLE", "STATE", "HEALTH", "CREATED", "IMAGE"}, rows)
	if st.options.all {
		p.printf("\nNot managed by starshift\n")
		table(p, []string{"SERVER", "CONTAINER", "STATE", "CREATED", "IMAGE"}, others)
	}
	return p.err
}
