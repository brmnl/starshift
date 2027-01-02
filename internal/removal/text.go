package removal

import (
	"fmt"
	"strconv"
	"strings"
)

// subject names an object in one line: its kind and its name, with the
// service and what the object is.
func subject(o Object) string {
	line := string(o.Kind) + " " + o.Name
	var parts []string
	if o.Service != "" && o.Kind != KindService {
		parts = append(parts, o.Service)
	}
	if o.Detail != "" {
		parts = append(parts, o.Detail)
	}
	if len(parts) > 0 {
		line += " (" + strings.Join(parts, ", ") + ")"
	}
	return line
}

// Line returns a kept object in one line: the object, the reason and,
// where a command removes it, that command.
func (k Kept) Line() string {
	line := subject(k.Object) + ": " + k.Reason
	if k.RemovedBy != "" {
		line += "; removed by " + k.RemovedBy
	}
	return line
}

// Line returns an object in one line.
func (o Object) Line() string { return subject(o) }

// servers states a number of servers in words.
func servers(count int) string {
	if count == 1 {
		return "1 server"
	}
	return strconv.Itoa(count) + " servers"
}

// heading states what the plan is of: the project, the environment, the
// servers and the scope.
func (p Plan) heading() []string {
	names := make([]string, 0, len(p.Servers))
	for _, server := range p.Servers {
		names = append(names, server.Name)
	}
	lines := []string{fmt.Sprintf("Removal from the project %s, environment %s, on %s: %s", p.Project, p.Environment, servers(len(names)), strings.Join(names, ", "))}
	selected := make([]string, 0, len(p.Services))
	for _, service := range p.Services {
		name := service.Name
		if service.Mark != MarkNone {
			name += " (" + string(service.Mark) + ")"
		}
		selected = append(selected, name)
	}
	switch {
	case p.ServiceScope:
		return append(lines, "Scope: the services "+strings.Join(selected, ", "))
	case len(selected) > 0:
		return append(lines, "Scope: the project and environment, with the stateful services "+strings.Join(selected, ", "))
	default:
		return append(lines, "Scope: the project and environment")
	}
}

// Lines returns the plan as the lines that a command prints: for each
// server what is removed, what is kept and why, and which services stop
// (OPR-032).
func (p Plan) Lines() []string {
	lines := p.heading()
	for _, server := range p.Servers {
		lines = append(lines, "", server.Name+":")
		lines = append(lines, server.Lines()...)
	}
	return lines
}

// Lines returns the plan of one server, indented below its name.
func (s Server) Lines() []string {
	var lines []string
	if s.Empty() {
		lines = append(lines, "  Removed: nothing")
	} else {
		lines = append(lines, "  Removed:")
		for _, object := range s.Removed {
			lines = append(lines, "    "+object.Line())
		}
	}
	if len(s.Kept) > 0 {
		lines = append(lines, "  Kept:")
		for _, kept := range s.Kept {
			lines = append(lines, "    "+kept.Line())
		}
	}
	if len(s.Effect) > 0 {
		lines = append(lines, "  Effect:")
		for _, service := range s.Effect {
			lines = append(lines, "    the service "+service+" stops")
		}
	}
	if s.Present {
		lines = append(lines, "  The project and environment are still present on this server.")
	}
	return lines
}

// Text returns the plan as one text that ends with a line feed.
func (p Plan) Text() string {
	return strings.Join(p.Lines(), "\n") + "\n"
}

// Question returns the question of the confirmation: it names the
// project, the environment and the number of servers (OPR-033).
func (p Plan) Question() string {
	return fmt.Sprintf("Remove this from the project %s, environment %s, on %s?", p.Project, p.Environment, servers(len(p.Servers)))
}
