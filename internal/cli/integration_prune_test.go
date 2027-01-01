//go:build integration

package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// pruneAll runs the command prune against two test servers and a registry
// with TLS: the list of a dry run as text and as a document, the refusal
// without a confirmation, the clean-up of both servers, and a second run
// that finds nothing.
//
// Cases OPR-036-1, OPR-036-2, OPR-036-3, OPR-036-4, OPR-036-8, OPR-036-9,
// OPR-037-1, OPR-037-4, OPR-039-1 and OPR-039-2 as far as two test servers without
// routes show them.
//
// Spec: HKS-004, OPR-036, OPR-037, OPR-039, OPR-031, IMG-043, IMG-044, SEC-023, REL-008, CLI-014, CLI-023
//
// TestIntegrationStatusLogsAndRemove runs it after the cases of remove,
// which leave one release on both servers and, on the first, objects that
// starshift does not manage.
func pruneAll(t *testing.T, project *deployProject) {
	t.Helper()
	ctx := context.Background()
	first, second := project.servers[0], project.servers[1]
	validators := schemaValidators(t)
	main := project.site(t, deployShape{names: []string{"web1", "web2"}})
	invoke := func(t *testing.T, wantClass exit.Class, wantCode exit.Code, args ...string) result {
		t.Helper()
		in := invocation{args: args, clock: true}
		got := main.run(in)
		t.Logf("%s", main.transcript(in, got))
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Fatalf("%s: got the exit class %d and the code %q, want %d and %q", strings.Join(args, " "), got.class, codeOf(got.err), wantClass, wantCode)
		}
		if left := main.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		return got
	}
	images := func(server *testserver.Server) string {
		return server.Docker(ctx, t, "image", "ls", "--digests", "--format", "{{.Repository}}@{{.Digest}}")
	}

	// Three more releases. With one previous release kept, the records of
	// the first two are beyond the retention, and only the second names the
	// image of the version v0.
	repository := project.registry.Address + "/shop/app@"
	unneeded := repository + project.registry.Publish(ctx, t, "shop/app", "v0", "LABEL build=0")
	for _, version := range []string{"v0", "v2", "v1"} {
		invoke(t, exit.Success, "", "deploy", "--version", version)
	}
	project.rewrite(t, main, deployShape{names: []string{"web1", "web2"}, more: "deploy:\n  keep_releases: 1\n" + hookNotes})
	kept := []string{repository + project.digestOne, repository + project.digestTwo}

	// On the first server: a leftover of web that runs, a task container
	// that has exited and one that runs, a release record that cannot be
	// read, and a stopped container of another project.
	run := func(name string, labels ...string) string {
		args := []string{"container", "run", "--detach", "--init", "--stop-timeout", "2", "--name", name}
		for _, label := range labels {
			args = append(args, "--label", label)
		}
		return strings.TrimSpace(first.Docker(ctx, t, append(args, kept[0], "/usr/bin/sleep", "600")...))
	}
	const project1, environment1, web1 = "dev.starshift.project=shop", "dev.starshift.environment=default", "dev.starshift.service=web"
	leftover := run("shop-default-web-left", project1, environment1, web1)
	exited := run("shop-default-web-task-1", project1, environment1, web1, "dev.starshift.task=report", "dev.starshift.run=000000000001")
	running := run("shop-default-web-task-2", project1, environment1, web1, "dev.starshift.task=report", "dev.starshift.run=000000000002")
	foreign := run("other-production-web", "dev.starshift.project=other", "dev.starshift.environment=production", web1)
	first.Docker(ctx, t, "container", "kill", exited, foreign)
	const releases = "/var/lib/starshift/projects/shop/default/releases"
	const unreadable = "1-20200101-000000-00000000.json"
	first.Exec(ctx, t, "cp", "/var/lib/starshift/VERSION", releases+"/"+unreadable)

	containers := func(server *testserver.Server) []string {
		return strings.Fields(server.Docker(ctx, t, "container", "ls", "--all", "--no-trunc", "--format", "{{.ID}}:{{.State}}"))
	}
	volumes := first.Docker(ctx, t, "volume", "ls", "--format", "{{.Name}}")
	networks := first.Docker(ctx, t, "network", "ls", "--no-trunc", "--format", "{{.ID}}")
	before, whole := containers(first), shopObjects(ctx, t, first)
	untouched := func(t *testing.T) {
		t.Helper()
		if after := shopObjects(ctx, t, first); after != whole || !strings.Contains(images(first), unneeded) {
			t.Errorf("what the first server holds: got %q and the images %q, want nothing changed: %q", after, images(first), whole)
		}
	}

	t.Run("dry_run", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "prune", "--dry-run")
		for _, want := range []string{
			"Clean-up of the project shop, environment default, on 2 servers: web1, web2",
			"container shop-default-web-left (web, leftover)", "container shop-default-web-task-1 ", "image " + unneeded,
			unreadable + " (release record that cannot be read)",
			"container shop-default-web-task-2 (web, task container): it has not exited",
			"Dry run: nothing was changed.",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got no %q in\n%s", want, got.stdout)
			}
		}
		document := invoke(t, exit.Success, "", "prune", "--dry-run", "--output", "json")
		if kind := checkDocument(t, validators, document); kind != "prune/v1" {
			t.Errorf("document of the dry run: got the kind %q, want prune/v1", kind)
		}
		untouched(t)
		if notes := notesOf(t, main); notes != "" {
			t.Errorf("entries that ran for the dry runs: got %q, want none", notes)
		}
	})
	t.Run("without_a_confirmation", func(t *testing.T) {
		got := invoke(t, exit.Refused, exit.ConfirmationRequired, "prune")
		if !strings.Contains(got.stderr, "image "+unneeded) || !strings.Contains(got.stderr, "--yes") {
			t.Errorf("standard error: got no list and no --yes in\n%s", got.stderr)
		}
		untouched(t)
	})
	t.Run("clean_up", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "prune", "--yes", "--output", "json")
		if kind := checkDocument(t, validators, got); kind != "prune/v1" {
			t.Errorf("document of the clean-up: got the kind %q, want prune/v1", kind)
		}
		// The entry receives the outcome, which is decided after the last
		// deletion.
		ran := "finally prune succeeded 0 [] [] [] web1,web2\n"
		if notes := notesOf(t, main); !strings.HasSuffix(notes, ran) || strings.Count(notes, " succeeded ") != 1 {
			t.Errorf("entries that ran for the clean-up: got %q, want %q last and once", notes, ran)
		}
		want := slices.DeleteFunc(slices.Clone(before), func(c string) bool {
			return strings.HasPrefix(c, leftover) || strings.HasPrefix(c, exited)
		})
		if after := containers(first); !slices.Equal(after, want) || !slices.Contains(after, running+":running") {
			t.Errorf("containers of the first server: got %q, want only the leftover and the exited task container gone: %q", after, want)
		}
		if after := first.Docker(ctx, t, "volume", "ls", "--format", "{{.Name}}"); after != volumes {
			t.Errorf("volumes of the first server: got %q, want %q", after, volumes)
		}
		if after := first.Docker(ctx, t, "network", "ls", "--no-trunc", "--format", "{{.ID}}"); after != networks {
			t.Errorf("networks of the first server: got %q, want %q", after, networks)
		}
		for index, server := range project.servers {
			held := images(server)
			if strings.Contains(held, unneeded) || !strings.Contains(held, kept[0]) || !strings.Contains(held, kept[1]) {
				t.Errorf("images of server %d: got %q, want %q gone and %q held", index+1, held, unneeded, kept)
			}
			// worker runs on the first server only, and no release since the
			// first one changed it: its container keeps the record of that
			// release.
			want := []string{"1", "3", "4"}
			if index == 1 {
				want = want[1:]
			}
			var numbers []string
			for _, record := range strings.Fields(server.Exec(ctx, t, "ls", releases)) {
				number, _, _ := strings.Cut(record, "-")
				numbers = append(numbers, number)
			}
			if !slices.Equal(numbers, want) {
				t.Errorf("release records of server %d: got the numbers %q, want %q", index+1, numbers, want)
			}
			if entries := strings.TrimSpace(server.Exec(ctx, t, "grep", "-c", `"kind":"prune"`, "/var/lib/starshift/audit.jsonl")); entries != "2" {
				t.Errorf("entries of prune in the audit log of server %d: got %q, want 2", index+1, entries)
			}
		}
	})
	t.Run("second_run_finds_nothing", func(t *testing.T) {
		got := invoke(t, exit.Success, "", "prune", "--yes")
		if !strings.Contains(got.stdout, "Nothing can be deleted.") || !strings.Contains(got.stdout, "prune: unchanged (exit class 0)") {
			t.Errorf("standard output: got\n%s\nwant the statement that nothing can be deleted", got.stdout)
		}
	})
	t.Run("rollback_to_the_kept_release", func(t *testing.T) {
		invoke(t, exit.Success, "", "rollback", "--yes")
		// The listing shortens a reference with a digest, and the
		// inspection states all of it.
		running := strings.Fields(second.Docker(ctx, t, "container", "ls", "--quiet", "--filter", "label="+project1, "--filter", "label="+web1))
		if len(running) != 1 {
			t.Fatalf("containers of web on the second server: got %q, want one that runs", running)
		}
		if got := strings.TrimSpace(second.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", running[0])); got != kept[1] {
			t.Errorf("image of web on the second server: got %q, want that of the version v2, %q", got, kept[1])
		}
	})
}
