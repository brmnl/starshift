package hook

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/output"
)

// lookingLikeHooks returns paths below a project root that look like
// hook scripts: by their names, their folders and their permission bits.
func lookingLikeHooks() []string {
	paths := []string{"starshift-hook", "hook", "hooks.sh", ".starshift/hook", ".starshift/hooks/run", ".git/hooks/pre-push", "bin/pre-deploy"}
	for _, point := range append(Points(), PreUpdate) {
		for _, folder := range []string{"", ".starshift/", ".starshift/hooks/", "hooks/", ".starshift/" + string(point) + ".d/", "hooks/" + string(point) + ".d/"} {
			paths = append(paths, folder+string(point), folder+string(point)+".sh")
		}
	}
	return paths
}

// plant writes an executable script to each of the paths. A script that
// runs writes its own path to the file executed in the project root.
func plant(t *testing.T, p *project) {
	t.Helper()
	for _, path := range lookingLikeHooks() {
		writeFile(t, p.path(path), []byte("#!/bin/sh\necho \""+path+"\" >>\""+p.path("executed")+"\"\n"), 0o755)
	}
	// The same names in the folder of the search path.
	for _, point := range Points() {
		p.script(string(point), "echo \"search path: "+string(point)+"\" >>\""+p.path("executed")+"\"")
	}
}

// runEveryPoint reads the declared entries of the configuration of a
// project and runs every hook point, in the order in which they can
// occur. It returns the results.
func runEveryPoint(t *testing.T, p *project, text string) []PointResult {
	t.Helper()
	declared, err := Entries(effectiveOf(t, p.root, text, "default"))
	if err != nil {
		t.Fatalf("Entries: got error %v, want none", err)
	}
	r := p.runner()
	var results []PointResult
	for _, point := range Points() {
		results = append(results, r.RunPoint(t.Context(), point, declared[point], known(p), place()))
	}
	return results
}

// HKS-003-1 at the level of the package: executable files that look like
// hook scripts, and no key hooks. Nothing runs at any hook point, and no
// event is emitted.
//
// Spec: HKS-003, HKS-001
func TestRun_OnlyDeclaredCommands_NoHooksKey(t *testing.T) {
	p := newProject(t)
	plant(t, p)
	for _, result := range runEveryPoint(t, p, base) {
		if len(result.Entries) != 0 || !result.Succeeded() {
			t.Errorf("result of %s: got %+v, want a hook point without entries", result.Point, result)
		}
	}
	if p.exists("executed") {
		t.Errorf("scripts that ran: got %q, want none: no file runs because of its name, its place or its permission bits", p.read("executed"))
	}
	if events := p.emitted(); len(events) != 0 {
		t.Errorf("events: got %+v, want none", events)
	}
}

// Nothing but the text of run of a declared entry is started: with one
// entry at one hook point, the one process that runs at any hook point
// is the shell with that text, and a script in the folder .starshift runs
// only because the text of an entry names it.
//
// Spec: HKS-003
func TestRun_OnlyDeclaredCommands(t *testing.T) {
	p := newProject(t)
	plant(t, p)
	const text = base + `hooks:
  pre-deploy:
    - name: declared
      run: |
        cat /proc/$$/cmdline >arguments
        .starshift/hooks/run
`
	results := runEveryPoint(t, p, text)
	for _, result := range results {
		want := 0
		if result.Point == PreDeploy {
			want = 1
		}
		if len(result.Entries) != want || !result.Succeeded() {
			t.Errorf("result of %s: got %+v, want %d entries that succeeded", result.Point, result, want)
		}
	}
	// The one script that ran is the one that the entry names.
	if got, want := strings.Fields(string(p.read("executed"))), []string{".starshift/hooks/run"}; !slices.Equal(got, want) {
		t.Errorf("scripts that ran: got %q, want %q", got, want)
	}
	// The one process that the package started is the shell with the
	// text of the entry.
	// The arguments are read from /proc, which macOS does not have; Linux
	// verifies them.
	if got, want := string(p.read("arguments")), "/bin/sh\x00-c\x00--\x00cat /proc/$$/cmdline >arguments\n.starshift/hooks/run\n\x00"; procExists() && got != want {
		t.Errorf("arguments of the process that ran:\n got %q\nwant %q", got, want)
	}
	started := 0
	for _, event := range p.emitted() {
		if begun, ok := event.(output.HookStarted); ok {
			started++
			if begun.Point != "pre-deploy" || begun.Entry != "declared" {
				t.Errorf("entry that started: got %s at %s, want the declared entry at pre-deploy", begun.Entry, begun.Point)
			}
		}
	}
	if started != 1 {
		t.Errorf("entries that started: got %d, want 1", started)
	}
}

// Reading the declared entries runs nothing: no entry, and no file that
// an entry names.
//
// Spec: HKS-003
func TestEntries_RunNothing(t *testing.T) {
	p := newProject(t)
	plant(t, p)
	var text strings.Builder
	text.WriteString(base + "hooks:\n")
	for _, point := range Points() {
		text.WriteString("  " + string(point) + ":\n    - echo " + string(point) + " >>executed\n    - run: .starshift/hooks/" + string(point) + "\n")
	}
	declared, err := Entries(effectiveOf(t, p.root, text.String(), "default"))
	if err != nil {
		t.Fatalf("Entries: got error %v, want none", err)
	}
	total := 0
	for _, entries := range declared {
		total += len(entries)
	}
	if total != 2*len(Points()) {
		t.Errorf("declared entries: got %d, want %d", total, 2*len(Points()))
	}
	New(Options{Directory: p.root})
	if _, err := os.Stat(p.path("executed")); err == nil {
		t.Errorf("scripts that ran while the entries were read: got %q, want none", p.read("executed"))
	}
}
