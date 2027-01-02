package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Where the gates G4 to G8 pass for the image of the content of the main
// branch (DST-044).
const (
	// gatesPullRequest: the gates passed on the pull request of the content,
	// whose record names the tree of caddy/ of the content. The image of the
	// main branch is published only with the digests of that record.
	gatesPullRequest = "pull-request"
	// gatesMain: no record of a pull request names that tree, so the image
	// pipeline passes the gates itself on the image of the main branch.
	gatesMain = "main"
)

var (
	// objectName is the name of a tree of git, with SHA-1 or with SHA-256.
	objectName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	// digestLine is a line of the file of digests that build.sh writes.
	digestLine = regexp.MustCompile(`^(\S+) (sha256:[0-9a-f]{64})$`)
)

// digestNames are the names of the file of digests: the image index and
// the image manifest of each platform of DST-043.
func digestNames() []string { return []string{"index", "linux/amd64", "linux/arm64"} }

// gates states where the gates G4 to G8 pass for the image of a revision.
type gates struct {
	// where is gatesPullRequest or gatesMain.
	where string
	// tree is the tree of caddy/ of the revision.
	tree string
	// reason says why, in one sentence.
	reason string
}

func runGates(ctx context.Context, out io.Writer, repo, revision, record string) error {
	g, err := decideGates(ctx, repo, revision, record)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "gates=%s\ntree=%s\nreason=%s\n", g.where, g.tree, strings.Join(strings.Fields(g.reason), " "))
	return err
}

// decideGates compares the tree of caddy/ of the revision with the record
// that the job "G7 identical build" of ci.yml kept for the pull request of
// the content: a directory with the file "tree", the tree of caddy/ that
// the gates tested, and the file "digests" of build.sh. An empty record
// means that none was found. Only a well-formed record that names the same
// tree lets the gates of the pull request stand; anything else leaves the
// gates to the main branch, which then tests its own image.
func decideGates(ctx context.Context, repo, revision, record string) (gates, error) {
	var g gates
	for _, argument := range []string{repo, revision} {
		if err := refuseOption(argument); err != nil {
			return g, err
		}
	}
	if revision == "" {
		return g, errors.New("-revision is needed")
	}
	output, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", revision+"^{commit}:caddy")
	if err != nil {
		return g, fmt.Errorf("the tree of caddy/ of %s: %w", revision, err)
	}
	g.tree = strings.TrimSpace(string(output))
	g.where = gatesMain
	if record == "" {
		g.reason = "No record of the gates of a pull request names the content: the gates run on the main branch."
		return g, nil
	}
	tested, err := readRecord(record)
	if err != nil {
		g.reason = fmt.Sprintf("The record of the gates of the pull request is not usable (%v): the gates run on the main branch.", err)
		return g, nil
	}
	if tested != g.tree {
		g.reason = fmt.Sprintf("The pull request tested the tree %s of caddy/; the content is the tree %s: the gates run on the main branch.", tested, g.tree)
		return g, nil
	}
	g.where = gatesPullRequest
	g.reason = fmt.Sprintf("The pull request tested the tree %s of caddy/, the tree of the content: the image of the main branch must have its digests.", g.tree)
	return g, nil
}

// readRecord reads the record of the gates of a pull request and returns
// the tree that it names.
func readRecord(dir string) (string, error) {
	content, err := os.ReadFile(filepath.Join(dir, "tree")) //nolint:gosec // The directory is an argument of the workflow that runs the command.
	if err != nil {
		return "", err
	}
	tree := strings.TrimSuffix(string(content), "\n")
	if !objectName.MatchString(tree) {
		return "", fmt.Errorf("the file tree holds %q, not the name of a tree", tree)
	}
	content, err = os.ReadFile(filepath.Join(dir, "digests")) //nolint:gosec // As above.
	if err != nil {
		return "", err
	}
	if _, err := parseDigests(content); err != nil {
		return "", fmt.Errorf("the file digests: %w", err)
	}
	return tree, nil
}

// parseDigests reads the file of digests that build.sh writes: one line
// "<name> sha256:<hex>" for the image index and for each platform, each
// name once and no other.
func parseDigests(content []byte) (map[string]string, error) {
	digests := map[string]string{}
	for line := range strings.Lines(string(content)) {
		line = strings.TrimSuffix(line, "\n")
		match := digestLine.FindStringSubmatch(line)
		if match == nil {
			return nil, fmt.Errorf("the line %q is not a name and a digest", line)
		}
		if _, ok := digests[match[1]]; ok {
			return nil, fmt.Errorf("%s is named twice", match[1])
		}
		digests[match[1]] = match[2]
	}
	for _, name := range digestNames() {
		if _, ok := digests[name]; !ok {
			return nil, fmt.Errorf("no digest of %s", name)
		}
	}
	if len(digests) != len(digestNames()) {
		return nil, fmt.Errorf("%d names, want %s", len(digests), strings.Join(digestNames(), ", "))
	}
	return digests, nil
}
