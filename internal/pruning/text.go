package pruning

import (
	"fmt"
	"strconv"
	"strings"
)

// words returns the kind as a list for people names it.
func (k Kind) words() string { return strings.ReplaceAll(string(k), "_", " ") }

// Line returns an object in one line: its kind, its name, and what it is,
// with its service and its release.
func (o Object) Line() string {
	line := o.Kind.words() + " " + o.Name
	var parts []string
	if o.Service != "" && o.Kind != KindService {
		parts = append(parts, o.Service)
	}
	if o.Release != "" && !strings.Contains(o.Name, o.Release) {
		parts = append(parts, "release "+o.Release)
	}
	if o.Detail != "" {
		parts = append(parts, o.Detail)
	}
	if len(parts) > 0 {
		line += " (" + strings.Join(parts, ", ") + ")"
	}
	return line
}

// Line returns a kept object in one line, with the reason and the
// commands that settle it.
func (k Kept) Line() string {
	line := k.Object.Line() + ": " + k.Reason
	if len(k.Next) > 0 {
		line += "; continue with " + strings.Join(k.Next, ", or ")
	}
	return line
}

// servers states a number of servers in words.
func servers(count int) string {
	if count == 1 {
		return "1 server"
	}
	return strconv.Itoa(count) + " servers"
}

// Protected states what the command never deletes (OPR-037).
const Protected = "Never deleted: current containers, the releases kept for rollback with their images, volumes, networks, the ingress and the audit log."

// Lines returns the list as the lines that the command prints.
func (l List) Lines() []string {
	names := make([]string, 0, len(l.Servers))
	for _, server := range l.Servers {
		names = append(names, server.Name)
	}
	lines := []string{
		fmt.Sprintf("Clean-up of the project %s, environment %s, on %s: %s", l.Project, l.Environment, servers(len(names)), strings.Join(names, ", ")),
		Protected,
	}
	for _, server := range l.Servers {
		lines = append(lines, "", server.Name+":")
		if server.Empty() {
			lines = append(lines, "  Deleted: nothing")
		} else {
			lines = append(lines, "  Deleted:")
			for _, object := range server.Candidates {
				lines = append(lines, "    "+object.Line())
			}
		}
		lines = append(lines, server.KeptLines()...)
	}
	return lines
}

// KeptLines returns what the command leaves on the server, with the
// reasons.
func (s Server) KeptLines() []string {
	if len(s.Kept) == 0 {
		return nil
	}
	lines := []string{"  Kept:"}
	for _, kept := range s.Kept {
		lines = append(lines, "    "+kept.Line())
	}
	return lines
}

// Question returns the question of the confirmation.
func (l List) Question() string {
	return fmt.Sprintf("Delete this from the project %s, environment %s, on %s?", l.Project, l.Environment, servers(len(l.Servers)))
}
