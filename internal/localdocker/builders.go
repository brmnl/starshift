package localdocker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
)

// userPlatformMark ends a platform that was set for a node by hand, in
// the lists of Buildx.
const userPlatformMark = "*"

// Node is one node of a builder.
type Node struct {
	// Name is the name of the node, and Status its state as Buildx names
	// it, such as "running" or "inactive".
	Name   string
	Status string
	// Platforms holds the platforms for which the node builds, such as
	// "linux/amd64". A node that does not run states none.
	Platforms []string
	// Problem is what Buildx reports for a node that it cannot reach, in
	// a form that is safe to show.
	Problem string
}

// Builder is one builder of Buildx.
type Builder struct {
	// Name is the name of the builder, and Driver the name of its driver,
	// such as "docker" or "docker-container".
	Name   string
	Driver string
	// Current states that this is the builder that Buildx selects by
	// default.
	Current bool
	// Problem is what Buildx reports for a builder that it cannot use, in
	// a form that is safe to show.
	Problem string
	Nodes   []Node
}

// Platforms returns the platforms for which the nodes of the builder
// build, each once, in the order in which the nodes state them. The
// result is empty for a builder of which no node runs.
func (b Builder) Platforms() []string {
	var platforms []string
	for _, node := range b.Nodes {
		for _, platform := range node.Platforms {
			if !slices.Contains(platforms, platform) {
				platforms = append(platforms, platform)
			}
		}
	}
	return platforms
}

// Fault returns the first problem that Buildx reports for the builder or
// for one of its nodes, or the empty string.
func (b Builder) Fault() string {
	if b.Problem != "" {
		return b.Problem
	}
	for _, node := range b.Nodes {
		if node.Problem != "" {
			return node.Problem
		}
	}
	return ""
}

// buildersQuery returns the arguments of the query that Builders starts.
// Buildx prints one JSON object in a line for every builder, and the same
// object again for each of its nodes. The query changes no builder: it
// creates, starts and removes none. Buildx keeps notes of its own below
// the configuration folder of Docker, and it writes the note of the
// builder in use on every start, this query included.
func buildersQuery() []string {
	return []string{"buildx", "ls", "--format", "{{json .}}"}
}

// Builders asks Buildx for its builders: each with its driver, with its
// platforms and with whether it is the one that Buildx selects by
// default. The errors are those of a query that has no answer; see
// QueryError and ErrNotFound.
func (c *Client) Builders(ctx context.Context) ([]Builder, error) {
	a, err := c.query(ctx, buildersQuery())
	if err != nil {
		return nil, err
	}
	if a.failed {
		reason := "the program failed"
		if a.message != "" {
			reason += ": " + a.message
		}
		return nil, &QueryError{Query: a.query, Reason: reason}
	}
	builders, understood := parseBuilders(a.stdout)
	if !understood {
		return nil, a.misunderstood()
	}
	return builders, nil
}

// builderDocument holds the members that are read of a JSON object that
// "docker buildx ls --format {{json .}}" prints.
//
// Buildx 0.30.1 with Docker 29.1.3 was observed on 31 December 2026: the
// default builder of the driver "docker" is printed with the members
// below, with Current set for the builder that is selected, and with the
// member Err in place of the driver where the engine does not answer.
type builderDocument struct {
	Name    string
	Driver  string
	Current bool
	Err     string
	Nodes   []struct {
		Name      string
		Status    string
		Err       string
		Platforms []string
	}
}

// parseBuilders reads the output of the query of Builders: JSON objects,
// one after the other. An object that names a builder a second time is
// passed over. It reports false for a text that holds no builder, for
// one that does not parse and for an object without a name.
func parseBuilders(output string) ([]Builder, bool) {
	var builders []Builder
	var names []string
	decoder := json.NewDecoder(strings.NewReader(output))
	for {
		var document builderDocument
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || strings.TrimSpace(document.Name) == "" {
			return nil, false
		}
		if slices.Contains(names, document.Name) {
			continue
		}
		names = append(names, document.Name)
		builder := Builder{Name: word(document.Name), Driver: word(document.Driver), Current: document.Current}
		if strings.TrimSpace(document.Err) != "" {
			builder.Problem = firstLine(document.Err)
		}
		for _, entry := range document.Nodes {
			node := Node{Name: word(entry.Name), Status: word(entry.Status)}
			if strings.TrimSpace(entry.Err) != "" {
				node.Problem = firstLine(entry.Err)
			}
			for _, platform := range entry.Platforms {
				if platform = word(strings.TrimSuffix(strings.TrimSpace(platform), userPlatformMark)); platform != "" {
					node.Platforms = append(node.Platforms, platform)
				}
			}
			builder.Nodes = append(builder.Nodes, node)
		}
		builders = append(builders, builder)
	}
	return builders, len(builders) > 0
}
