package inventory

import (
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// untouched is the observed state of every error of this package: a
// selection is evaluated before a server is contacted.
const untouched = "no server was contacted and nothing was changed"

// syntax states the form of a selection, as the cause of a selection that
// does not have it.
const syntax = "a selection is a list of terms separated by commas; a term is a name, the word all, a pattern with * or ?, " +
	"or several of these joined with +, and a - before a term makes it an exclusion"

// invalidValue returns the usage error for a selection that is malformed
// or does not fit the command.
func invalidValue(message, cause, next string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageInvalidValue,
		Message:  message,
		Cause:    cause,
		Observed: untouched,
		Next:     []exit.Action{{Action: next}},
	}
}

// unknownTarget returns the usage error for a term that selects nothing
// that is declared.
func unknownTarget(message, cause, next string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownTarget,
		Message:  message,
		Cause:    cause,
		Observed: untouched,
		Next:     []exit.Action{{Action: next}},
	}
}

// emptySelection returns the usage error for a selection that leaves
// nothing to act on.
func emptySelection(message, cause, next string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageEmptySelection,
		Message:  message,
		Cause:    cause,
		Observed: untouched,
		Next:     []exit.Action{{Action: next}},
	}
}

// malformed reports a term that is empty or malformed. fault holds the
// words that follow the number of the term.
func (of target) malformed(number int, fault string) *exit.StructuredError {
	return invalidValue(
		fmt.Sprintf("the selection of %s is malformed: term %d%s", of.option, number, fault),
		syntax,
		"correct the term; the terms are counted from 1 over every use of "+of.option,
	)
}

// noMatch reports a pattern that matches nothing.
func (of target) noMatch(pattern, declared string) *exit.StructuredError {
	whole := "as a whole"
	if of.groups {
		whole += ", never the name of a group"
	}
	return unknownTarget(
		fmt.Sprintf("the pattern %s of %s matches no %s; %s", pattern, of.option, of.one, declared),
		fmt.Sprintf("a pattern matches the names of %s %s: * stands for any sequence of characters and ? for one character", of.many, whole),
		"correct the pattern, or name the "+of.many,
	)
}

// emptyTerm reports a term whose operands leave nothing.
func (of target) emptyTerm(t term) *exit.StructuredError {
	cause := "the term selects nothing"
	if len(t.operands) > 1 {
		cause = fmt.Sprintf("operands joined with + select the %s that every operand selects, and these operands share none", of.many)
	}
	return emptySelection(
		fmt.Sprintf("term %d of %s, %s, selects no %s", t.number, of.option, t.text, of.one),
		cause,
		"correct the term or leave it out",
	)
}

// onlyExclusions reports a selection without a term that selects.
func (of target) onlyExclusions(terms []term) *exit.StructuredError {
	form := wordAll + "," + written(terms)
	return emptySelection(
		fmt.Sprintf("the selection of %s holds only exclusions: one term must select %s; write %s for every %s without the excluded ones", of.option, of.many, form, of.one),
		"an exclusion removes from what the other terms select and selects nothing itself",
		fmt.Sprintf("give %s the value %s", of.option, form),
	)
}

// nothingRemains reports a selection whose exclusions remove everything
// that its other terms select.
func (of target) nothingRemains(terms []term) *exit.StructuredError {
	var exclusions []string
	for _, t := range terms {
		if t.exclusion {
			exclusions = append(exclusions, t.text)
		}
	}
	return emptySelection(
		fmt.Sprintf("the selection %s of %s is empty: %s %s every %s that the other terms select",
			written(terms), of.option, listed(exclusions), plural(len(exclusions), "removes", "remove"), of.one),
		"the result of a selection is what its terms select, without what its exclusions select",
		"correct the selection so that it selects one "+of.one+" or more",
	)
}

// unknownServer reports a name that is neither a server nor a group.
func (inv *Inventory) unknownServer(name string) *exit.StructuredError {
	of := ofServers()
	return unknownTarget(
		fmt.Sprintf("%s names %s, which is neither a server nor a group of the inventory; %s", of.option, name, inv.declaredServers()),
		"a name in a selection of servers is the name of a server or of a group of the environment "+inv.Environment,
		"name a server or a group of the inventory",
	)
}

// unknownService reports a name that is no service of the configuration.
// recorded is true for a command that read the records of the targeted
// servers, none of which names the service either.
func (inv *Inventory) unknownService(name string, recorded bool) *exit.StructuredError {
	of := ofServices()
	known, cause := "", ""
	if recorded {
		known = " and is named by no record of the targeted servers"
		cause = ", or of a service that a record of a targeted server names"
	}
	return unknownTarget(
		fmt.Sprintf("%s names %s, which is no service of the configuration%s; %s", of.option, name, known, inv.declaredServices()),
		"a name in a selection of services is the name of a service of the environment "+inv.Environment+cause+"; services have no groups",
		"name a service of the configuration",
	)
}

// disabled reports a service that a selection names and that is disabled
// in the environment. read states that the records of the targeted
// servers were read for a command that accepts a disabled service which
// a record names, and that none names this one.
func (inv *Inventory) disabled(name string, read bool) *exit.StructuredError {
	cause := "the effective configuration of the environment holds enabled: false for the service, and this command does not act on a disabled service"
	next := []exit.Action{
		{Action: "select another service, or enable the service in the environment"},
		{Action: "see what an earlier deployment left of the service on the servers", Command: "starshift status --services " + name},
		{Action: "remove what an earlier deployment left of the service", Command: "starshift remove --services " + name},
	}
	observed := untouched
	if read {
		cause = "the effective configuration of the environment holds enabled: false for the service, and no record of the targeted servers names it: nothing of it is deployed there"
		next, observed = next[:1], "nothing was changed"
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceDisabled,
		Message:  fmt.Sprintf("the service %s is disabled in the environment %s", name, inv.Environment),
		Scope:    exit.Scope{Service: name},
		Cause:    cause,
		Observed: observed,
		Next:     next,
	}
}

// nonePlaced reports a command that acts on services and is limited to
// servers on which none of them is placed.
func (inv *Inventory) nonePlaced(selected []bool, services []Service, used []bool) *exit.StructuredError {
	names := make([]string, len(services))
	for i, service := range services {
		names[i] = service.Name
	}
	return emptySelection(
		fmt.Sprintf("the selection leaves nothing to act on: %s selects %s, and %s %s %s",
			ofServers().option, listed(inv.namesAt(selected)),
			plural(len(names), "the service ", "the services ")+listed(names), plural(len(names), "uses", "use"), listed(inv.namesAt(used))),
		"a command that acts on services acts on the servers that are both selected and used by those services",
		"select a server that the services use, or leave "+ofServers().option+" out",
	)
}

// unplaced reports services that are placed on no server, so that a
// command has nothing to act on.
func (inv *Inventory) unplaced(services []Service) *exit.StructuredError {
	names := make([]string, len(services))
	for i, service := range services {
		names[i] = service.Name
	}
	return emptySelection(
		fmt.Sprintf("the selection leaves nothing to act on: %s %s placed on no server of the inventory",
			plural(len(names), "the service ", "the services ")+listed(names), plural(len(names), "is", "are")),
		"a command that acts on services acts on the servers on which they are placed",
		"select a service that is placed on a server",
	)
}

// notOne reports a selection of several servers for a command that acts
// on exactly one.
func (inv *Inventory) notOne(selected []bool) *exit.StructuredError {
	names := inv.namesAt(selected)
	return invalidValue(
		fmt.Sprintf("the command acts on exactly one server, and %s selects %d: %s", ofServers().option, len(names), listed(names)),
		"the selection resolves to more than one server",
		"select one of the listed servers with "+ofServers().option,
	)
}

// needsOne reports a command that acts on exactly one server and received
// no selection, for an inventory of several servers.
func (inv *Inventory) needsOne() *exit.StructuredError {
	return invalidValue(
		fmt.Sprintf("the command acts on exactly one server and needs %s: %s", ofServers().option, inv.declaredServers()),
		ofServers().option+" may be omitted only when the inventory holds one server",
		"select one server with "+ofServers().option,
	)
}

// needsSelection reports a command that acts on several servers only when
// a selection names them, for an inventory of several servers.
func (inv *Inventory) needsSelection() *exit.StructuredError {
	of := ofServers()
	return invalidValue(
		fmt.Sprintf("the command needs %s, because the inventory holds %d servers; %s %s selects every server", of.option, len(inv.Servers), of.option, wordAll),
		of.option+" may be omitted only when the inventory holds one server",
		fmt.Sprintf("select the servers with %s, or every server with %s %s", of.option, of.option, wordAll),
	)
}

// declaredServers names the servers and the groups of the inventory for a
// message.
func (inv *Inventory) declaredServers() string {
	servers := make([]string, len(inv.Servers))
	for i, server := range inv.Servers {
		servers[i] = server.Name
	}
	groups := make([]string, len(inv.Groups))
	for i, group := range inv.Groups {
		groups[i] = group.Name
	}
	text := "the inventory holds " + plural(len(servers), "the server ", "the servers ") + listed(servers)
	if len(groups) == 0 {
		return text + " and no group"
	}
	return text + " and " + plural(len(groups), "the group ", "the groups ") + listed(groups)
}

// declaredServices names the services of the configuration for a message:
// those of the environment, and apart from them the disabled ones.
func (inv *Inventory) declaredServices() string {
	var enabled, disabled []string
	for _, service := range inv.Services {
		if service.Enabled {
			enabled = append(enabled, service.Name)
		} else {
			disabled = append(disabled, service.Name)
		}
	}
	text := "the configuration declares no service that is enabled"
	if len(enabled) > 0 {
		text = "the configuration declares " + plural(len(enabled), "the service ", "the services ") + listed(enabled)
	}
	if len(disabled) > 0 {
		text += "; disabled in the environment " + inv.Environment + ": " + listed(disabled)
	}
	return text
}

// namesAt returns the names of the servers of a set in the order of the
// inventory.
func (inv *Inventory) namesAt(set []bool) []string {
	var names []string
	for place, holds := range set {
		if holds {
			names = append(names, inv.Servers[place].Name)
		}
	}
	return names
}

// plural returns one for a count of one and many otherwise.
func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// listed writes names as a list for a message, such as "a, b and c".
func listed(names []string) string {
	switch len(names) {
	case 0:
		return "none"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
