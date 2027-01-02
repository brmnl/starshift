package volumes

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Final states what a deletion is. The plan shows it (DAT-042).
const Final = "The deletion cannot be undone, and starshift keeps no copy."

// counted states a number of things in words.
func counted(count int, thing string) string {
	if count == 1 {
		return "1 " + thing
	}
	return strconv.Itoa(count) + " " + thing + "s"
}

// total returns the number of volumes of the plan.
func (p Plan) total() int {
	total := 0
	for _, server := range p.Servers {
		total += len(server.Volumes)
	}
	return total
}

// Lines returns the plan as the lines that the command prints: one for
// each volume and server, and below it what the deletion means for the
// services of the server.
func (p Plan) Lines() []string {
	holders := p.Holders()
	lines := []string{
		fmt.Sprintf("Volumes to delete of the project %s, environment %s, on %s: %s", p.Project, p.Environment, counted(len(holders), "server"), strings.Join(holders, ", ")),
		Final,
		"",
	}
	for _, server := range p.Servers {
		for _, volume := range server.Volumes {
			lines = append(lines, "  "+volume.Line(server.Name))
			for _, note := range volume.notes() {
				lines = append(lines, "    "+note)
			}
		}
	}
	return lines
}

// Line returns a volume of the plan in one line: its Docker name, the
// server, the time of its creation, what declares it, and its size.
func (v Volume) Line(server string) string {
	created := "creation time not recorded"
	if !v.Created.IsZero() {
		created = "created " + v.Created.UTC().Format(time.RFC3339)
	}
	size := "size not reported"
	if v.Sized {
		size = "size " + amount(v.Size)
	}
	return v.Docker + " on " + server + ": " + strings.Join([]string{created, v.declared(), size}, "; ")
}

// declared states what declares the volume.
func (v Volume) declared() string {
	var by []string
	for _, part := range []struct {
		kind  string
		names []string
	}{{"service", v.Services}, {"task", v.Tasks}} {
		switch len(part.names) {
		case 0:
		case 1:
			by = append(by, "the "+part.kind+" "+part.names[0])
		default:
			by = append(by, "the "+part.kind+"s "+strings.Join(part.names, ", "))
		}
	}
	if len(by) == 0 {
		return "no longer declared in the configuration"
	}
	return "still declared in the configuration by " + strings.Join(by, " and ")
}

// notes states what the records of the server say about the volume.
func (v Volume) notes() []string {
	var notes []string
	for _, service := range v.Recorded {
		notes = append(notes, "the record of the stateful service "+service+" names this volume: the data of "+service+" is lost")
	}
	for _, service := range v.Unread {
		notes = append(notes, "the record of the stateful service "+service+" cannot be read, so it is not known whether "+service+" has its data in this volume")
	}
	return notes
}

// amount returns a number of bytes with a binary unit and one decimal. The
// value is cut, so it never states more than was reported.
func amount(bytes int64) string {
	if bytes < 1<<10 {
		return strconv.FormatInt(bytes, 10) + " B"
	}
	unit, length := "", int64(1)
	for _, next := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if bytes < length<<10 {
			break
		}
		unit, length = next, length<<10
	}
	tenths := bytes/length*10 + bytes%length*10/length
	return fmt.Sprintf("%d.%d %s", tenths/10, tenths%10, unit)
}

// Question is the question that the command asks before it takes a lock.
func (p Plan) Question() string {
	return "Delete " + counted(p.total(), "volume") + " with all data on " + counted(len(p.Holders()), "server") + "?"
}

// Typed is the text that a person types to confirm the plan (DAT-042).
func (p Plan) Typed() string { return p.Project + "-" + p.Environment }

// Describe names a container of a refusal.
func (c Container) Describe() string {
	what := ""
	switch {
	case c.Own && c.Task:
		what = "a task container"
	case c.Own && c.Service != "":
		what = "of the service " + c.Service
	case c.Project != "":
		what = "of the project " + c.Project + ", environment " + c.Environment
	default:
		what = "not created by starshift"
	}
	return c.Name + " (" + what + ", " + string(c.State) + ")"
}

// Words states in words what became of a volume.
func (s State) Words() string {
	switch s {
	case StatePlanned:
		return "would be deleted"
	case StateDeleted:
		return "deleted"
	case StateUnknown:
		return "not known whether it was deleted"
	case StateGone:
		return "no longer existed"
	}
	return "kept"
}
