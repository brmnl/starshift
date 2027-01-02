//go:build integration

package testserver

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// ownerVariable makes the test binary a test process that creates objects
// and then waits to be killed. Its value is the name of the objects.
const ownerVariable = "TESTSERVER_LEFTOVERS_OWNER"

// kinds returns the kinds of the objects that a test server has.
func kinds() []string { return []string{"container", "image", "volume", "network"} }

// imageOf returns the name of the image of the objects with the name. It
// begins with no prefix of the tests, as the name of an image that the
// program under test builds.
func imageOf(name string) string { return "app-of-" + name }

// TestLeftoversOwner is the other process of TestSweep and no test of its
// own.
func TestLeftoversOwner(t *testing.T) {
	name := os.Getenv(ownerVariable)
	if name == "" {
		t.Skip("the other process of TestSweep")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	create := func(command string, args ...string) {
		if _, err := Create(ctx, t, commandTimeout, command, args...); err != nil {
			t.Fatal(err)
		}
	}
	directory := t.TempDir()
	for file, content := range map[string]string{"Dockerfile": "FROM scratch\nCOPY name /name\n", "name": name} {
		if err := os.WriteFile(filepath.Join(directory, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	create("network create", "--", name)
	create("volume create", "--", name)
	create("build", "--tag", imageOf(name), "--", directory)
	// The container is never started: its image holds no program.
	create("container create", "--name", name, "--network", name, "--mount", "type=volume,src="+name+",dst=/data", "--", imageOf(name), "/name")
	if _, err := os.Stdout.WriteString("\ncreated\n"); err != nil {
		t.Fatal(err)
	}
	// The other process holds the standard input open and kills this one.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startOwner starts a test process that creates one object of each kind and
// waits until they exist. The returned function kills it with SIGKILL, so
// that it runs no clean-up.
func startOwner(ctx context.Context, t *testing.T, name string) (kill func()) {
	t.Helper()
	process := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLeftoversOwner$", "-test.count=1") //nolint:gosec // The test binary itself.
	process.Env = append(os.Environ(), ownerVariable+"="+name)
	stdin, err := process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	kill = func() {
		if !ended {
			ended = true
			_ = process.Process.Kill()
			_ = process.Wait()
			_ = stdin.Close()
		}
	}
	t.Cleanup(kill)
	var output strings.Builder
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		if lines.Text() == "created" {
			return kill
		}
		output.WriteString(lines.Text() + "\n")
	}
	t.Fatalf("the other test process created no objects:\n%s", output.String())
	return nil
}

// existing returns the kinds of which an object with the name exists.
func existing(ctx context.Context, t *testing.T, name string) []string {
	t.Helper()
	var found []string
	for _, kind := range kinds() {
		list := []string{kind, "ls", "--format", "{{.Name}}"}
		switch kind {
		case "container":
			list = []string{kind, "ls", "--all", "--format", "{{.Names}}"}
		case "image":
			list = []string{kind, "ls", "--format", "{{.Repository}}"}
		}
		output, err := docker(ctx, commandTimeout, list...)
		if err != nil {
			t.Fatal(err)
		}
		object := name
		if kind == "image" {
			object = imageOf(name)
		}
		if slices.Contains(strings.Fields(output), object) {
			found = append(found, kind)
		}
	}
	return found
}

// sweepNow sweeps once, after any sweep of another process.
func sweepNow(ctx context.Context, t *testing.T) {
	t.Helper()
	for {
		removed, swept, err := sweep(ctx, os.TempDir())
		if err != nil {
			// An object of another process is no concern of this test.
			t.Logf("sweep: %v", err)
		}
		if swept {
			t.Logf("removed: %q", removed)
			return
		}
		if !sleep(ctx, pollInterval) {
			t.Fatal("another process sweeps without an end")
		}
	}
}

// A process that is killed runs no clean-up: the next sweep removes its
// container, image, volume and network. The objects of a process that
// still runs stay, and so do an object without the label and one whose
// lock file does not exist, whatever their names are.
func TestSweep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	names := make([]string, 4)
	for i := range names {
		var err error
		if names[i], err = newName(); err != nil {
			t.Fatal(err)
		}
	}
	killed, running, unlabelled, unknown := names[0], names[1], names[2], names[3]
	for _, name := range names {
		t.Cleanup(func() {
			for _, kind := range existing(context.WithoutCancel(ctx), t, name) {
				object := name
				if kind == "image" {
					object = imageOf(name)
				}
				if _, err := docker(context.WithoutCancel(ctx), removeTimeout, kind, "rm", "--force", "--", object); err != nil {
					t.Errorf("clean-up: %v", err)
				}
			}
		})
	}

	kill := startOwner(ctx, t, killed)
	end := startOwner(ctx, t, running)
	// A network without a container is what a test server is at first.
	if _, err := docker(ctx, commandTimeout, "container", "rm", "--", running); err != nil {
		t.Fatal(err)
	}
	if _, err := docker(ctx, commandTimeout, "volume", "create", "--", unlabelled); err != nil {
		t.Fatal(err)
	}
	if _, err := docker(ctx, commandTimeout, "volume", "create", "--label", ownerLabel+"="+ownerPrefix+"0000000000000000"+ownerSuffix, "--", unknown); err != nil {
		t.Fatal(err)
	}

	sweepNow(ctx, t)
	if got := existing(ctx, t, killed); !slices.Equal(got, kinds()) {
		t.Fatalf("objects of a process that runs: got %q, want %q", got, kinds())
	}
	kill()
	if got := existing(ctx, t, killed); !slices.Equal(got, kinds()) {
		t.Logf("objects of the killed process before the sweep: %q; another process swept", got)
	}
	sweepNow(ctx, t)
	for name, want := range map[string][]string{
		killed:     nil,
		running:    {"image", "volume", "network"},
		unlabelled: {"volume"},
		unknown:    {"volume"},
	} {
		if got := existing(ctx, t, name); !slices.Equal(got, want) {
			t.Errorf("objects of %s after the sweep: got %q, want %q", name, got, want)
		}
	}
	end()
	sweepNow(ctx, t)
	if got := existing(ctx, t, running); len(got) != 0 {
		t.Errorf("objects of the second process after its end: got %q, want none", got)
	}
}

// The lock of a process that has ended is held until a program that it
// started to create an object has ended too. Another program of it does not
// hold the lock.
func TestOwner_LockOutlivesTheProcessInCreatingPrograms(t *testing.T) {
	directory := t.TempDir()
	own, err := newOwner(directory)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != own.name || !ownerFile.MatchString(own.name) {
		t.Fatalf("lock files: got %v and the error %v, want the one file %s", entries, err, own.name)
	}
	ended := func() bool {
		t.Helper()
		file, err := os.OpenFile(filepath.Join(directory, own.name), os.O_RDWR, 0) //nolint:gosec // The lock file of this test.
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		return lock(file) == nil
	}
	start := func(held ...*os.File) (stop func()) {
		program := exec.CommandContext(context.Background(), "sleep", "60")
		program.ExtraFiles = held
		if err := program.Start(); err != nil {
			t.Fatal(err)
		}
		stop = sync.OnceFunc(func() { _ = program.Process.Kill(); _ = program.Wait() })
		t.Cleanup(stop)
		return stop
	}
	start()
	stop := start(own.file)
	if ended() {
		t.Error("lock of a process that runs: got a free lock, want a held one")
	}
	// Closing the file is what the kernel does when the process ends.
	if err := own.file.Close(); err != nil {
		t.Fatal(err)
	}
	if ended() {
		t.Error("lock while a program that creates an object runs: got a free lock, want a held one")
	}
	stop()
	if !ended() {
		t.Error("lock after the program has ended: got a held lock, want a free one")
	}
}

// Only a program that creates an object inherits the lock, and the object
// gets the label that names the lock file.
func TestCreate_PassesTheLockAndTheLabel(t *testing.T) {
	ctx := context.Background()
	own, err := ownLock(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	// This program in the place of docker writes its arguments, and whether
	// the descriptor after the three standard ones is the lock file: what
	// started the test can have left another file open there.
	directory := t.TempDir()
	standIn := `#!/bin/sh
{ printf '%s ' "$@"; if [ /dev/fd/3 -ef '` + filepath.Join(os.TempDir(), own.name) + `' ]; then echo with the lock; else echo without; fi; } >> "$0.log"
`
	if err := os.WriteFile(filepath.Join(directory, "docker"), []byte(standIn), 0o700); err != nil { //nolint:gosec // The program of this test has to be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := Create(ctx, t, commandTimeout, "network create", "--", "name"); err != nil {
		t.Fatal(err)
	}
	if _, err := docker(ctx, commandTimeout, "network", "ls"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(directory, "docker.log")) //nolint:gosec // The file of this test.
	if err != nil {
		t.Fatal(err)
	}
	if want := "network create --label " + ownerLabel + "=" + own.name + " -- name with the lock\nnetwork ls without\n"; string(got) != want {
		t.Errorf("starts of docker: got %q, want %q", got, want)
	}
}

// An image with the label is removed with all its names, and so is an
// image that was built from it, which inherits the label. An image that a
// container uses stays with its names until the container is gone, and an
// image without the label stays, whatever its name is.
func TestSweep_Images(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// The owner of this test is a lock file of its own, which is released
	// as the kernel does it at the end of a process.
	own, err := newOwner(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := newName()
	if err != nil {
		t.Fatal(err)
	}
	used, parent, child, plain := imageOf(base)+"-used", imageOf(base)+"-parent", imageOf(base)+"-child", imageOf(base)+"-plain"
	further := parent + ":further"
	container := "user-of-" + base
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		if _, err := docker(ctx, removeTimeout, "container", "rm", "--force", "--", container); err != nil {
			t.Errorf("clean-up: %v", err)
		}
		if _, err := docker(ctx, removeTimeout, "image", "rm", "--force", "--", used, parent, further, child, plain); err != nil {
			t.Errorf("clean-up: %v", err)
		}
	})
	build := func(name, from string, options ...string) {
		t.Helper()
		directory := t.TempDir()
		// The content differs, so that no two of them are one image.
		for file, content := range map[string]string{"Dockerfile": "FROM " + from + "\nCOPY name /" + name + "\n", "name": name} {
			if err := os.WriteFile(filepath.Join(directory, file), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := docker(ctx, buildTimeout, slices.Concat([]string{"build", "--tag", name}, options, []string{"--", directory})...); err != nil {
			t.Fatal(err)
		}
	}
	label := []string{"--label", ownerLabel + "=" + own.name}
	build(used, "scratch", label...)
	build(parent, "scratch", label...)
	build(child, parent)
	build(plain, "scratch")
	for _, args := range [][]string{
		{"image", "tag", "--", parent, further},
		// Its name has no prefix of the tests, so that it stays itself.
		{"container", "create", "--name", container, "--", used, "/name"},
	} {
		if _, err := docker(ctx, commandTimeout, args...); err != nil {
			t.Fatal(err)
		}
	}
	// left returns the names that remain.
	left := func() []string {
		t.Helper()
		output, err := docker(ctx, commandTimeout, "image", "ls", "--format", "{{.Repository}}:{{.Tag}}")
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, name := range strings.Fields(output) {
			if strings.HasPrefix(name, imageOf(base)) {
				found = append(found, name)
			}
		}
		slices.Sort(found)
		return found
	}
	if err := own.file.Close(); err != nil {
		t.Fatal(err)
	}
	sweepNow(ctx, t)
	if got, want := left(), []string{plain + ":latest", used + ":latest"}; !slices.Equal(got, want) {
		t.Errorf("images while a container uses one: got %q, want %q", got, want)
	}
	if _, err := docker(ctx, removeTimeout, "container", "rm", "--", container); err != nil {
		t.Fatal(err)
	}
	sweepNow(ctx, t)
	if got, want := left(), []string{plain + ":latest"}; !slices.Equal(got, want) {
		t.Errorf("images after the container is gone: got %q, want %q", got, want)
	}
}
